package runs

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dsoftwareinc/gh-actions-manager/v2/internal/github"
)

// deploymentsSnapshot is what a waiting run waited for when last asked, or why GitHub didn't say.
type deploymentsSnapshot struct {
	pending []github.PendingDeployment
	err     error
}

// approval is the prompt to approve or reject the deployments a run waits for.
type approval struct {
	run     github.WorkflowRun
	mine    []github.PendingDeployment // those the user may review
	others  []github.PendingDeployment
	comment textinput.Model
}

type (
	deploymentsMsg struct {
		runID int64
		deploymentsSnapshot
	}
	reviewedMsg struct {
		run          github.WorkflowRun
		environments string
		state        string
		err          error
	}
)

func (v *runsView) loadDeployments(run github.WorkflowRun) tea.Cmd {
	if run.Status != "waiting" {
		return nil
	}
	api, repo := v.api, v.repo
	return func() tea.Msg {
		pending, err := api.PendingDeployments(repo, run.ID)
		return deploymentsMsg{run.ID, deploymentsSnapshot{pending, err}}
	}
}

func (v *runsView) deploymentsLoaded(msg deploymentsMsg) {
	if old, ok := v.deployments[msg.runID]; ok && msg.err != nil && old.err == nil {
		return // keep what is known
	}
	v.deployments[msg.runID] = msg.deploymentsSnapshot
}

// waitingFor returns the names of the environments a waiting run waits for, "" if it isn't waiting or they aren't
// known.
func (v *runsView) waitingFor(run github.WorkflowRun) string {
	if run.Status != "waiting" {
		return ""
	}
	return environmentNames(v.deployments[run.ID].pending)
}

func environmentNames(deployments []github.PendingDeployment) string {
	names := make([]string, len(deployments))
	for i, d := range deployments {
		names[i] = d.Environment.Name
	}
	return strings.Join(names, ", ")
}

// runName is how messages name a run: CI #123.
func runName(run github.WorkflowRun) string { return fmt.Sprintf("%s #%d", run.Name, run.RunNumber) }

// startApproval opens the prompt for the selected run, or says why there is nothing to approve.
func (v *runsView) startApproval() tea.Cmd {
	run, ok := v.selectedRun()
	if !ok {
		return nil
	}
	known, loaded := v.deployments[run.ID]
	switch {
	case run.Status != "waiting":
		v.status = runName(run) + " isn't waiting for approval"
		return nil
	case !loaded:
		v.status = "Loading the deployments of " + runName(run) + "…"
		return nil
	case known.err != nil:
		v.status = "Can't load the deployments of " + runName(run) + ": " + github.ErrorMessage(known.err)
		return nil
	case len(known.pending) == 0:
		v.status = runName(run) + " isn't waiting for approval"
		return nil
	}
	a := &approval{run: run, comment: newTextInput("")}
	for _, d := range known.pending {
		if d.CurrentUserCanApprove {
			a.mine = append(a.mine, d)
		} else {
			a.others = append(a.others, d)
		}
	}
	if len(a.mine) == 0 {
		v.status = whoCanApprove(a.others)
		return nil
	}
	v.approval = a
	return a.comment.Focus()
}

func whoCanApprove(deployments []github.PendingDeployment) string {
	var names []string
	for _, d := range deployments {
		for _, r := range d.Reviewers {
			name := r.Reviewer.Login
			if r.Type == "Team" {
				name = r.Reviewer.Slug
			}
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return environmentNames(deployments) + " has no reviewers: nothing to approve"
	}
	return "Only " + strings.Join(names, ", ") + " can approve " + environmentNames(deployments)
}

func (v *runsView) handleApprovalKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "ctrl+c":
		v.approval = nil
		return nil
	case "enter":
		return v.review(github.StateApproved)
	case "ctrl+r":
		return v.review(github.StateRejected)
	}
	var cmd tea.Cmd
	v.approval.comment, cmd = v.approval.comment.Update(msg)
	return cmd
}

func (v *runsView) review(state string) tea.Cmd {
	a := v.approval
	v.approval = nil
	review := github.DeploymentReview{State: state, Comment: a.comment.Value()}
	for _, d := range a.mine {
		review.EnvironmentIDs = append(review.EnvironmentIDs, d.Environment.ID)
	}
	names := environmentNames(a.mine)
	v.status = map[string]string{github.StateApproved: "Approving ", github.StateRejected: "Rejecting "}[state] +
		names + " for " + runName(a.run) + "…"
	api, repo := v.api, v.repo
	return func() tea.Msg {
		err := api.ReviewDeployments(repo, a.run.ID, review)
		return reviewedMsg{run: a.run, environments: names, state: state, err: err}
	}
}

func (v *runsView) reviewed(msg reviewedMsg) tea.Cmd {
	if msg.err != nil {
		verb := map[string]string{github.StateApproved: "approve", github.StateRejected: "reject"}[msg.state]
		v.status = fmt.Sprintf("Can't %s %s: %s", verb, msg.environments, github.ErrorMessage(msg.err))
		if s := github.ErrorStatus(msg.err); s == http.StatusForbidden || s == http.StatusNotFound {
			v.status += " (you must be a required reviewer, and the token needs access: the repo scope for a " +
				"classic token)"
		}
		return nil
	}
	v.status = map[string]string{github.StateApproved: "Approved ", github.StateRejected: "Rejected "}[msg.state] +
		msg.environments + " for " + runName(msg.run)
	delete(v.deployments, msg.run.ID)
	cmds := []tea.Cmd{v.loadRuns()}
	if run, ok := v.selectedRun(); ok && run.ID == msg.run.ID {
		cmds = append(cmds, v.loadJobs(run))
	}
	return tea.Batch(cmds...)
}

// minCommentWidth is the room the prompt keeps for the comment, giving up parts of its text for it.
const minCommentWidth = 10

// renderApproval renders the prompt in the footer. In a narrow window it shortens its question, then its keys.
func (v *runsView) renderApproval() string {
	a := v.approval
	var mine []string
	for _, d := range a.mine {
		name := d.Environment.Name
		if left := waitTimerLeft(d, v.now()); left != "" {
			name += ", " + left + " wait timer left"
		}
		mine = append(mine, name)
	}
	names := strings.Join(mine, ", ")
	full := "Approve " + names + " for " + runName(a.run) + "?"
	withOthers := full
	if len(a.others) > 0 {
		withOthers += " (" + environmentNames(a.others) + ": not yours)"
	}
	keys := "enter approve · ctrl+r reject · esc cancel"
	short := "enter · ctrl+r reject · esc"
	for _, parts := range [][2]string{
		{" " + withOthers + " comment: ", keys}, {" " + full + " comment: ", keys}, {" " + full + " ", short},
		{" Approve " + names + "? ", short}, {" Approve? ", short}, {" Approve? ", "enter · esc"},
	} {
		room := v.width - ansi.StringWidth(parts[0]) - ansi.StringWidth(parts[1]) - 3 // " · "
		if room <= minCommentWidth {
			continue
		}
		setInputWidth(&a.comment, room-1) // the cursor takes a cell after the text
		return fit(styleAccent.Render(parts[0])+a.comment.View()+styleFaint.Render(" · "+parts[1]), v.width)
	}
	return fit(" Approve? enter · esc", v.width)
}

// waitTimerLeft returns how long an environment's wait timer still runs, in minutes, "" if it doesn't.
func waitTimerLeft(d github.PendingDeployment, now time.Time) string {
	if d.WaitTimer == 0 || d.WaitTimerStartedAt.IsZero() {
		return ""
	}
	left := d.WaitTimerStartedAt.Add(time.Duration(d.WaitTimer) * time.Minute).Sub(now)
	if left <= 0 {
		return ""
	}
	return fmt.Sprintf("%dm", int((left+time.Minute-1)/time.Minute))
}
