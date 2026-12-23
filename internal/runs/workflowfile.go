package runs

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"go.yaml.in/yaml/v3"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// workflowsDir is where a repository keeps its workflow files. The path of a run or a workflow is somewhere else for
// those GitHub manages, such as Dependabot's: they have no file.
const workflowsDir = ".github/workflows/"

// fileKey is a workflow file as it is at a commit, which never changes.
type fileKey struct{ path, sha string }

// workflowFile is a workflow file and the lines its jobs are defined on. err says why there is none.
type workflowFile struct {
	loading bool
	err     error
	lines   []string
	jobs    []jobDef
}

// jobDef is a job's definition: its key under jobs:, its name if it has one, and the index of its line.
type jobDef struct {
	key, name string
	line      int
}

// fileSelection is what the file was last scrolled to: a job, or one of its steps.
type fileSelection struct {
	job  int64
	step int
}

type fileMsg struct {
	key     fileKey
	content []byte
	err     error
}

func parseWorkflowFile(content []byte) *workflowFile {
	f := &workflowFile{}
	for _, line := range strings.Split(strings.TrimSuffix(string(content), "\n"), "\n") {
		f.lines = append(f.lines, sanitizeLogText(line))
	}
	var doc yaml.Node
	if yaml.Unmarshal(content, &doc) != nil {
		return f
	}
	jobs := yamlValue(yamlRoot(&doc), "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return f
	}
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		def := jobDef{key: jobs.Content[i].Value, line: jobs.Content[i].Line - 1}
		if name := yamlValue(jobs.Content[i+1], "name"); name != nil && !strings.Contains(name.Value, "${{") {
			def.name = name.Value
		}
		f.jobs = append(f.jobs, def)
	}
	return f
}

// yamlRoot returns the top node of a document, nil if it is empty.
func yamlRoot(doc *yaml.Node) *yaml.Node {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil
	}
	return resolveAlias(doc.Content[0])
}

// yamlValue returns the value of a key of a mapping, nil if n isn't one or lacks the key.
func yamlValue(n *yaml.Node, key string) *yaml.Node {
	if n = resolveAlias(n); n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return resolveAlias(n.Content[i+1])
		}
	}
	return nil
}

func resolveAlias(n *yaml.Node) *yaml.Node {
	if n != nil && n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

// jobLine returns the index of the line that defines the job a run names name: its key, its name:, or for the jobs of
// a matrix ("build (ubuntu)") and of a reusable workflow ("deploy / push"), what comes before. 0 if none matches.
func (f *workflowFile) jobLine(name string) int {
	names := []string{name}
	cut := len(name)
	for _, sep := range []string{" (", " / "} {
		if i := strings.Index(name, sep); i >= 0 {
			cut = min(cut, i)
		}
	}
	if cut < len(name) {
		names = append(names, name[:cut])
	}
	for _, name := range names {
		if name == "" {
			continue
		}
		for _, j := range f.jobs {
			if j.key == name {
				return j.line
			}
		}
		for _, j := range f.jobs {
			if j.name == name {
				return j.line
			}
		}
	}
	return 0
}

// text is what the log pane shows: the selected job's log, or the run's workflow file.
func (v *runsView) text() *textPane {
	if v.fileShown {
		return &v.file
	}
	return &v.textPane
}

func (v *runsView) renderText(keepOffset bool) {
	if v.fileShown {
		v.renderFile(keepOffset)
	} else {
		v.renderLog(keepOffset)
	}
}

func (v *runsView) toggleFile() tea.Cmd {
	v.fileShown = !v.fileShown
	return v.syncFile()
}

// syncFile makes the workflow file shown follow the selection: the selected run's file, scrolled to the selected job
// when that changed.
func (v *runsView) syncFile() tea.Cmd {
	if !v.fileShown {
		return nil
	}
	run, ok := v.selectedRun()
	if !ok {
		v.fileKey, v.fileAt = fileKey{}, fileSelection{}
		v.file.clearSearch()
		v.renderFile(false)
		return nil
	}
	key := fileKey{path: run.Path, sha: run.HeadSHA}
	if key != v.fileKey {
		v.fileKey, v.fileAt = key, fileSelection{}
		v.renderFile(false)
	}
	f := v.files[key]
	if f == nil && !strings.HasPrefix(key.path, workflowsDir) {
		f = &workflowFile{err: fmt.Errorf("%s has no workflow file in the repository", key.path)}
		v.files[key] = f
		v.renderFile(false)
	}
	if f == nil {
		return v.later(paneRuns, func() tea.Cmd { return v.loadFile(key) })
	}
	job, step := v.selectedJobAndStep()
	if at := (fileSelection{job, step}); at != v.fileAt && !f.loading {
		v.fileAt = at
		v.file.scrollToLine(f.jobLine(v.logJob.Name), 0)
	}
	return nil
}

func (v *runsView) loadFile(key fileKey) tea.Cmd {
	if v.files[key] != nil {
		return nil
	}
	v.files[key] = &workflowFile{loading: true}
	api, repo := v.api, v.repo
	return func() tea.Msg {
		content, err := api.GetFileAt(repo, key.path, key.sha)
		return fileMsg{key: key, content: content, err: err}
	}
}

func (v *runsView) fileLoaded(msg fileMsg) tea.Cmd {
	switch {
	case msg.err == nil:
		v.files[msg.key] = parseWorkflowFile(msg.content)
	case errors.Is(msg.err, github.ErrNotFound):
		v.files[msg.key] = &workflowFile{err: fmt.Errorf("%s not found at %s", msg.key.path, shortSHA(msg.key.sha))}
	default:
		v.files[msg.key] = &workflowFile{err: &fileLoadError{msg.err}}
	}
	if msg.key != v.fileKey {
		return nil
	}
	v.fileAt = fileSelection{}
	v.renderFile(false)
	return v.syncFile()
}

// fileLoadError is a failure that another try may not meet, unlike a file that doesn't exist.
type fileLoadError struct{ err error }

func (e *fileLoadError) Error() string { return "Can't load the workflow file: " + e.err.Error() }
func (e *fileLoadError) Unwrap() error { return e.err }

// retryFile loads the file shown again if it failed to load.
func (v *runsView) retryFile() tea.Cmd {
	var failed *fileLoadError
	if f := v.files[v.fileKey]; !v.fileShown || f == nil || !errors.As(f.err, &failed) {
		return nil
	}
	delete(v.files, v.fileKey)
	v.renderFile(false)
	return v.loadFile(v.fileKey)
}

// renderFile fills the log pane with the workflow file, or with why there is none.
func (v *runsView) renderFile(keepOffset bool) {
	p := &v.file
	p.lines, p.matches, p.gutter, p.viewport.LeftGutterFunc = nil, nil, 0, viewport.NoGutter
	f := v.files[v.fileKey]
	switch {
	case v.fileKey == fileKey{}:
	case f == nil || f.loading:
		p.lines = []string{styleFaint.Render("Loading the workflow file…")}
	case f.err != nil:
		p.lines = []string{styleRed.Render(f.err.Error())}
	default:
		for _, line := range f.lines {
			p.lines = append(p.lines, p.highlight(line))
		}
		digits := len(strconv.Itoa(len(f.lines)))
		p.gutter = digits + 2
		p.viewport.LeftGutterFunc = func(c viewport.GutterContext) string {
			if c.Soft || c.Index >= len(f.lines) {
				return strings.Repeat(" ", digits+2)
			}
			return styleFaint.Render(fmt.Sprintf("%*d  ", digits, c.Index+1))
		}
		p.padForGutter()
	}
	p.setLines(keepOffset)
}

func (v *runsView) fileTitle() string {
	if v.fileKey == (fileKey{}) {
		return "[3] Workflow"
	}
	title := "[3] Workflow · " + v.fileKey.path + " @ " + shortSHA(v.fileKey.sha)
	// GitHub runs the default branch's copy of the file for this event, but head_sha is the pull request's commit.
	if run, ok := v.selectedRun(); ok && run.Event == "pull_request_target" {
		title += " · may differ from what ran"
	}
	return title
}

func shortSHA(sha string) string { return sha[:min(7, len(sha))] }

// fileJobLines returns the lines of the job definitions of the file shown.
func (v *runsView) fileJobLines() []int {
	f := v.files[v.fileKey]
	if f == nil {
		return nil
	}
	lines := make([]int, len(f.jobs))
	for i, j := range f.jobs {
		lines[i] = j.line
	}
	return lines
}
