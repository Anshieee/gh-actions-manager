package runs

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// downloads are the artifacts being downloaded. The view's update loop starts them and drops them when they end; once
// the program has ended, stop removes what the remaining ones left on the disk.
type downloads struct{ active map[int64]*download }

func newDownloads() *downloads { return &downloads{active: map[int64]*download{}} }

// stop cancels the downloads that still run, and removes their files.
func (ds *downloads) stop() {
	for _, d := range ds.active {
		d.cancel()
	}
}

// download is an artifact on its way to a folder named after it. Its files stay in a hidden folder next to that one
// until they are complete.
type download struct {
	artifact github.Artifact
	dir      string // the folder to create
	received int64  // as last reported to the update loop

	mu        sync.Mutex // for the fields below and the files, which a command and cancel both use
	cancelled bool
	body      io.ReadCloser
	tmp       string
	zip       *os.File
}

type (
	downloadProgressMsg struct {
		d        *download
		received int64
	}
	downloadDoneMsg struct {
		d     *download
		files int
		err   error
	}
)

// downloadChunk is how much is downloaded between two updates of the progress.
const downloadChunk = 256 << 10

var (
	errFolderExists = errors.New("the folder already exists")
	errCancelled    = errors.New("cancelled")
)

// outsideError is an entry of a zip that would be written outside the folder it is unzipped into, or is a link.
type outsideError struct{ name string }

func (e *outsideError) Error() string { return "a file outside its folder: " + e.name }

// startDownload downloads the selected artifact, or says why it can't.
func (v *runsView) startDownload() tea.Cmd {
	artifacts := v.shownArtifacts()
	if v.artifactList.index >= len(artifacts) {
		return nil
	}
	a := artifacts[v.artifactList.index]
	d := &download{artifact: a, dir: filepath.Join(v.downloadDir, a.Name)}
	switch {
	case v.downloads.active[a.ID] != nil:
		v.status = a.Name + " is already downloading"
		return nil
	case !plainFileName(a.Name):
		v.status = fmt.Sprintf("Can't download an artifact named %q", a.Name)
		return nil
	case isExpired(a, v.now()):
		v.status = v.expiredText(a)
		return nil
	case exists(d.dir):
		v.status = v.downloadErrorText(a, errFolderExists)
		return nil
	}
	v.downloads.active[a.ID] = d
	api, repo := v.api, v.repo
	return func() tea.Msg {
		body, err := api.DownloadArtifact(repo, a.ID)
		if err != nil {
			return downloadDoneMsg{d: d, err: err}
		}
		if err := d.begin(body); err != nil {
			return d.fail(err)
		}
		return downloadProgressMsg{d: d}
	}
}

// plainFileName reports whether an artifact's name can name a folder in the current one.
func plainFileName(name string) bool {
	if strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	return name != "." && !strings.ContainsAny(name, "/\\") && filepath.IsLocal(name)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// begin makes the temporary folder and the file the zip goes to.
func (d *download) begin(body io.ReadCloser) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.body = body
	if d.cancelled {
		return errCancelled
	}
	var err error
	if d.tmp, err = os.MkdirTemp(filepath.Dir(d.dir), "."+filepath.Base(d.dir)+".download-*"); err != nil {
		return err
	}
	d.zip, err = os.Create(filepath.Join(d.tmp, "artifact.zip"))
	return err
}

// next downloads a chunk, and unzips the artifact after the last one.
func (d *download) next(received int64) tea.Msg {
	// Reading waits for the network: it is done without the lock, so that cancel doesn't wait.
	chunk := make([]byte, downloadChunk)
	n, err := io.ReadFull(d.body, chunk)
	last := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
	if err != nil && !last {
		return d.fail(err)
	}
	received += int64(n)
	files, err := d.store(chunk[:n], received, last)
	switch {
	case err != nil:
		return d.fail(err)
	case last:
		d.cleanUp()
		return downloadDoneMsg{d: d, files: files}
	}
	return downloadProgressMsg{d: d, received: received}
}

// store writes a chunk of the zip. After the last one, it unzips it and gives the folder its name.
func (d *download) store(chunk []byte, size int64, last bool) (files int, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cancelled {
		return 0, errCancelled
	}
	if _, err := d.zip.Write(chunk); err != nil || !last {
		return 0, err
	}
	content := filepath.Join(d.tmp, "files")
	if files, err = unzip(d.zip, size, content); err != nil {
		return 0, err
	}
	// Renaming would replace an empty folder on Linux.
	if exists(d.dir) {
		return 0, errFolderExists
	}
	return files, os.Rename(content, d.dir)
}

func (d *download) fail(err error) tea.Msg {
	d.cleanUp()
	return downloadDoneMsg{d: d, err: err}
}

// cancel stops the download, which writes nothing from then on, and removes its files.
func (d *download) cancel() {
	d.mu.Lock()
	d.cancelled = true
	d.mu.Unlock()
	d.cleanUp()
}

// cleanUp closes the download and removes its temporary folder.
func (d *download) cleanUp() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.body != nil {
		_ = d.body.Close()
	}
	if d.zip != nil {
		_ = d.zip.Close()
	}
	if d.tmp != "" {
		_ = os.RemoveAll(d.tmp)
	}
}

// percent is how much of the artifact has arrived, below 100 until its files are in place.
func (d *download) percent() int64 {
	if d.artifact.Size <= 0 {
		return 0
	}
	return min(99, d.received*100/d.artifact.Size)
}

// unzip extracts a zip into dir, which it creates, and returns the number of files. It refuses an entry that would
// land outside dir, and links.
func unzip(r io.ReaderAt, size int64, dir string) (files int, err error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return 0, err
	}
	if err := os.Mkdir(dir, 0o777); err != nil {
		return 0, err
	}
	for _, entry := range z.File {
		name := strings.ReplaceAll(entry.Name, `\`, "/")
		mode := entry.Mode()
		if !filepath.IsLocal(filepath.FromSlash(name)) || !(mode.IsRegular() || mode.IsDir()) {
			return 0, &outsideError{entry.Name}
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if mode.IsDir() {
			if err := os.MkdirAll(target, 0o777); err != nil {
				return 0, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o777); err != nil {
			return 0, err
		}
		if err := extract(entry, target, 0o666|mode.Perm()&0o111); err != nil {
			return 0, err
		}
		files++
	}
	return files, nil
}

func extract(entry *zip.File, target string, mode os.FileMode) error {
	from, err := entry.Open()
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, from)
	return errors.Join(err, to.Close())
}

func (v *runsView) downloadDone(msg downloadDoneMsg) {
	a := msg.d.artifact
	delete(v.downloads.active, a.ID)
	if msg.err != nil {
		v.status = v.downloadErrorText(a, msg.err)
		return
	}
	plural := "s"
	if msg.files == 1 {
		plural = ""
	}
	v.status = fmt.Sprintf("Downloaded %s to ./%s (%d file%s)", a.Name, a.Name, msg.files, plural)
}

func (v *runsView) downloadErrorText(a github.Artifact, err error) string {
	var outside *outsideError
	switch status := github.ErrorStatus(err); {
	case errors.Is(err, errFolderExists):
		return fmt.Sprintf("./%s already exists: move it to download %s again", a.Name, a.Name)
	case errors.As(err, &outside):
		return fmt.Sprintf("%s has a file outside its folder: %s", a.Name, sanitizeLogText(outside.name))
	case status == http.StatusGone:
		return v.expiredText(a)
	case status == http.StatusUnauthorized && !v.hasToken:
		return "Downloading an artifact needs a token: run gh auth login, or pass --github-token"
	default:
		return fmt.Sprintf("Can't download %s: %s", a.Name, github.ErrorMessage(err))
	}
}

func (v *runsView) expiredText(a github.Artifact) string {
	if a.ExpiresAt.IsZero() || a.ExpiresAt.After(v.now()) {
		return a.Name + " has expired"
	}
	return a.Name + " expired on " + a.ExpiresAt.In(v.loc).Format("Jan 2")
}

// askToQuit quits, unless artifacts are being downloaded: it asks first.
func (v *runsView) askToQuit() tea.Cmd {
	if len(v.downloads.active) == 0 {
		return tea.Quit
	}
	v.quitAsked = true
	return nil
}

// quitQuestionShows reports whether q asked its question, and the downloads it is about still run.
func (v *runsView) quitQuestionShows() bool { return v.quitAsked && len(v.downloads.active) > 0 }

func (v *runsView) quitQuestion() string {
	var names []string
	for _, d := range v.downloads.active {
		names = append(names, d.artifact.Name)
	}
	if len(names) == 1 {
		return names[0] + " is still downloading: q again to quit and drop it"
	}
	slices.Sort(names)
	return strings.Join(names, ", ") + " are still downloading: q again to quit and drop them"
}
