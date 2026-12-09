package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

type ShellTool struct {
	timeout time.Duration
	sandbox string

	wall func() (shellWall, error)

	holder shellHolder

	notePlan func(configurationFolderWhole bool)

	left leftJobs

	accountHomeState func(safe bool) (off bool, reach AccountHomeReach, scope string)
	safeNow          func() bool

	extraEnv []string

	windowsUTF8 func() bool

	sandboxOff func() bool
}

func (t *ShellTool) notePlanNow(configurationFolderWhole bool) {
	if t.notePlan != nil {
		t.notePlan(configurationFolderWhole)
	}
}

func (t *ShellTool) relayed() bool { return t.windowsUTF8 == nil || t.windowsUTF8() }

type shellStart struct {
	bin         string
	argv        []string
	env         []string
	mark        string
	constrained string
}

const (
	shellRelayLanguage = "language"
	shellRelayStart    = "start"
)

const ReasonShellRelayFailed = "SHELL_RELAY_FAILED"

const ReasonShellCommandTooLong = "SHELL_COMMAND_TOO_LONG"

func shellRelayFailed(reason string) string {
	return "the host's starter could not start your shell: " + strings.TrimRight(reason, ". ") + ". Nothing of your command ran."
}

func (s shellStart) relayFailure(output []byte) (string, bool) {
	if s.mark == "" {
		return "", false
	}
	for _, line := range strings.Split(string(output), "\n") {
		i := strings.Index(line, s.mark+" ")
		if i < 0 {
			continue
		}
		kind, reason, _ := strings.Cut(strings.TrimSpace(line[i+len(s.mark)+1:]), " ")
		if kind == shellRelayLanguage && s.constrained != "" {
			return s.constrained, true
		}
		return shellRelayFailed(strings.ToValidUTF8(strings.TrimSpace(reason), "\uFFFD")), true
	}
	return "", false
}

type shellWall struct {
	none     bool
	kept     []*firewall.Rule
	roots    []string
	boundary bool

	settings ShellWallSettings

	login []string
}

func shellWallRefusal(err error) Result {
	if held := (*rootsHeldError)(nil); errors.As(err, &held) {
		return Refusal(ReasonShellRootHeld, held.Error())
	}
	return shellWallCause(err)
}

type shellSaidWhole interface {
	error
	saidWhole() (code string, whole bool)
}

const ReasonShellCredentialLocationLink = "SHELL_CREDENTIAL_LOCATION_LINK"

func shellWallCause(cause error) Result {
	if own := shellSaidWhole(nil); errors.As(cause, &own) {
		if code, whole := own.saidWhole(); whole {
			return Refusal(code, own.Error())
		}
	}
	return Refusal(ReasonShellWallUnavailable, shellWallUnavailable(cause))
}

const leftJobsAtLinkWait = 2 * time.Second

func (t *ShellTool) refusedOverLink(r Result) Result {
	rep, err := t.left.endAtRefusal(leftJobsAtLinkWait)
	t.endWall()
	if said := shellLinkEndedJobs(rep, err); said != "" {
		r.Error += said
	}
	return r
}

func shellLinkEndedJobs(rep LeftJobsReport, err error) string {
	n := rep.ReadEmpty + rep.ShowMember + rep.NotKnown + rep.RefusedEmpty
	if n == 0 && rep.Unended == 0 && err == nil {
		return ""
	}
	said := fmt.Sprintf(" Before this answer the host ended the %d job(s) earlier commands had left running, and the sandbox they ran in: they could see what that link led to.", n)
	if rep.Unended > 0 {
		said += fmt.Sprintf(" %d of them could not be sent KILL and are held.", rep.Unended)
	}
	return said
}

type wallDrainsLeft interface {
	error
	drainsLeftJobs() bool
}

func (t *ShellTool) refusedAtWall(werr error) Result {
	r := shellWallCause(werr)
	if own := shellSaidWhole(nil); errors.As(werr, &own) {
		if code, whole := own.saidWhole(); whole {
			switch code {
			case ReasonShellCredentialLocationLink:
				return t.refusedOverLink(r)
			case ReasonShellKeptFileReplaceable:
				return t.refusedOverKeptFile(r)
			}
		}
	}
	if drain := wallDrainsLeft(nil); errors.As(werr, &drain) && drain.drainsLeftJobs() {
		return t.refusedOverKeptFile(r)
	}
	return r
}

func (t *ShellTool) refusedOverKeptFile(r Result) Result {
	rep, err := t.left.endAtRefusal(leftJobsAtLinkWait)
	t.endWall()
	r.Error += shellKeptFileEndedJobs(rep, err)
	return r
}

const (
	shellKeptFileEndedSeen    = " Work earlier commands left running was ended first, with the wall it ran behind, because a file the host keeps now lies where that work could reach it."
	shellKeptFileEndedNotSeen = " Work earlier commands left running was told to end, with the wall it ran behind, because a file the host keeps now lies where that work could reach it, but its end was not seen for all of it: some of it may still be running behind the earlier wall."
)

func shellKeptFileEndedJobs(rep LeftJobsReport, err error) string {
	unseen := rep.ShowMember + rep.NotKnown + rep.Unended
	if rep.ReadEmpty+rep.RefusedEmpty+unseen == 0 && err == nil {
		return ""
	}
	if unseen > 0 || err != nil {
		return shellKeptFileEndedNotSeen
	}
	return shellKeptFileEndedSeen
}

const ReasonShellKeptFileReplaceable = "SHELL_KEPT_FILE_REPLACEABLE"

const ReasonShellWallUnavailable = "SHELL_WALL_UNAVAILABLE"

func shellWallUnavailable(cause error) string {
	return "the shell did not run: on this system it runs only behind the operating system's wall, and the wall could not be built: " + cause.Error()
}

const shellLeftJob = "the command left a job running"

const (
	shellLeftJobNotKnown = "the command may have left a job running; whether it did could not be read"
)

func shellLeftJobAtBound(bound int, known bool) string {
	if !known {
		return fmt.Sprintf("the command's process group was sent KILL because %d jobs are already kept; whether it had left a job running could not be read", bound)
	}
	return fmt.Sprintf("the command left a job running, and its process group was sent KILL because %d jobs are already kept", bound)
}

func shellLeftJobUnsent(err error) string {
	return "the command's process group could not be sent KILL and is held: " + err.Error()
}

func shellUnendedHeld(n int) string {
	return fmt.Sprintf("%d process group(s) left by earlier commands could not be sent KILL and are held", n)
}

const ReasonShellJobsUnended = "SHELL_JOBS_UNENDED"

func shellJobsUnended(cause error) string {
	return "the shell did not run: the host could not end what earlier commands left running: " + cause.Error()
}

const ReasonShellKeeperUnavailable = "SHELL_KEEPER_UNAVAILABLE"

func shellKeeperUnavailable(cause error) string {
	return "the shell did not run: the process that holds its process group could not be started: " + cause.Error()
}

func (t *ShellTool) keeperFor(tree *shellTree) (Result, bool) {
	if err := t.left.admit(); err != nil {
		return Refusal(ReasonShellJobsUnended, shellJobsUnended(err)), false
	}
	if err := tree.hold(&t.left); err != nil {
		return Refusal(ReasonShellKeeperUnavailable, shellKeeperUnavailable(err)), false
	}
	return Result{}, true
}

func (t *ShellTool) startFailed(err error, tree *shellTree) string {
	msg := err.Error() + fmt.Sprintf(" [sandbox=%q]", t.sandbox)
	if aerr := tree.abandon(); aerr != nil {
		msg += "; " + shellLeftJobUnsent(aerr)
	}
	return msg
}

func (t *ShellTool) sayLeftJob(result *Result, out keepOutcome) {
	switch {
	case out.unsent != nil:
		result.addStatus(shellLeftJobUnsent(out.unsent))
	case out.atBound > 0:
		result.addStatus(shellLeftJobAtBound(out.atBound, out.known))
	case out.retained && out.known:
		result.addStatus(shellLeftJob)
	case out.retained:
		result.addStatus(shellLeftJobNotKnown)
	}
	if n := t.left.unendedCount(); n > 0 {
		result.addStatus(shellUnendedHeld(n))
	}
}

var errShellCeiling = errors.New("the shell's ceiling was reached")

const ReasonShellTimeout = "SHELL_TIMEOUT"

const ReasonShellExit = "SHELL_EXIT"

func (t *ShellTool) Name() string { return "shell" }
func (t *ShellTool) Description() string {
	safe := false
	if t.safeNow != nil {
		safe = t.safeNow()
	}
	return t.DescriptionIn(safe)
}

func (t *ShellTool) DescriptionIn(safe bool) string {

	relay := ""
	if t.relayed() {
		relay = shellRelayDescription
	}
	var sandboxOff bool
	var homeSuffix string
	if t.accountHomeState != nil {
		var reach AccountHomeReach
		var scope string
		sandboxOff, reach, scope = t.accountHomeState(safe)
		homeSuffix = shellAccountHomeSuffixFor(reach, sandboxOff, scope)
	} else if t.sandboxOff != nil {
		sandboxOff = t.sandboxOff()
	}
	return "Execute a command with the host shell (" + shellDialect + ")." + shellWallDescriptionNow(sandboxOff) + homeSuffix + relay
}

func (t *ShellTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{"type": "string", "description": shellDialect + " command to execute"},
			"cwd":     map[string]any{"type": "string", "description": "Directory to run the command in: a path in your home or a granted root, relative to your home or absolute. Relative paths in the command are read from it. Default: your home. Use it instead of cd: the sandbox check does not follow a cd inside the command"},
		},
		"required": []string{"command"},
	}
}

func (t *ShellTool) Execute(ctx context.Context, args map[string]any) (Result, error) {
	command, _ := args["command"].(string)
	if command == "" {
		return Refusal(ReasonArgumentsRequired, "command is required"), nil
	}
	if t.sandbox == "" {
		return Result{Error: "shell unavailable: no sandbox configured"}, nil
	}

	dir := t.sandbox
	if cwd, _ := args["cwd"].(string); cwd != "" {
		dir = from(t.sandbox, cwd)
	}

	ctx, cancel := context.WithTimeoutCause(ctx, t.timeout, errShellCeiling)
	defer cancel()

	start, err := shellCommand(command, dir, t.relayed())
	if err != nil {
		return Refusal(ReasonShellCommandTooLong, err.Error()), nil
	}

	w := shellWall{boundary: true}

	t.forgetPlan()
	if t.wall != nil {
		got, err := t.wall()
		if err != nil {
			return shellWallRefusal(err), nil
		}
		w = got
	}
	wbin, wargv, wfiles, release, werr := t.walledStart(w, dir, start)
	if werr != nil {
		return t.refusedAtWall(werr), nil
	}
	defer release()
	cmd := exec.CommandContext(ctx, wbin, wargv...)

	cmd.ExtraFiles = wfiles

	tree := &shellTree{}
	if refused, ok := t.keeperFor(tree); !ok {
		return refused, nil
	}
	prepareTree(cmd, tree)

	releaseToken, terr := wallProcess(cmd, w)
	if terr != nil {
		return shellWallCause(terr), nil
	}
	defer releaseToken()

	var killed, asked atomic.Bool
	cmd.Cancel = shellCancel(tree, cmd, &killed, &asked)
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = dir
	cmd.Env = append(append(shellEnv(t.sandbox), start.env...), t.extraEnv...)

	cmd.Stdin = strings.NewReader("")

	buf := &cappedBuffer{cap: shellOutputCap}
	cmd.Stdout = buf
	cmd.Stderr = buf

	if err := cmd.Start(); err != nil {

		return Result{Error: t.startFailed(err, tree)}, nil
	}

	if aerr := tree.adopt(cmd, w.boundary); aerr != nil {

		_ = tree.kill(cmd)
		_ = cmd.Wait()
		_ = tree.abandon()
		tree.close()
		return shellWallCause(aerr), nil
	}
	defer tree.close()
	err = cmd.Wait()

	if ctx.Err() == nil {
		if why, failed := start.relayFailure(buf.buf.Bytes()); failed {
			return Result{Error: why, ReasonCode: ReasonShellRelayFailed}, nil
		}
	}

	captured := buf.result()

	result := captured
	if err != nil {
		var ee *exec.ExitError
		switch {
		case ctx.Err() != nil:

			result.Interrupted = true
			if errors.Is(context.Cause(ctx), errShellCeiling) {
				result.ReasonCode = ReasonShellTimeout
			}
			result.addInterrupted(t.endedBy(ctx), asked.Load())
		case errors.As(err, &ee):
			result.addStatus(fmt.Sprintf("exit status %d", ee.ExitCode()))
		case errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil:

			result.addStatus(
				fmt.Sprintf("exit status %d; a process the command left running still held its output after the exit — output from here on is not captured", cmd.ProcessState.ExitCode()))
		default:

			result.Error = err.Error() + fmt.Sprintf(" [sandbox=%q]", t.sandbox)
		}
	}

	t.sayLeftJob(&result, tree.keep(killed.Load()))

	recordExitStatus(&result, cmd.ProcessState)
	return result, nil
}

func (t *ShellTool) walledStart(w shellWall, dir string, start shellStart) (string, []string, []*os.File, func(), error) {
	wbin, wargv, wfiles, release, werr := start.bin, start.argv, []*os.File(nil), func() {}, error(nil)
	if !w.none {
		wbin, wargv, wfiles, release, werr = t.behindTheWall(w, dir, start.bin, start.argv)
	}
	return wbin, wargv, wfiles, release, werr
}

func recordExitStatus(result *Result, state *os.ProcessState) {
	if !result.Interrupted && result.Error == "" && state != nil {
		if code := state.ExitCode(); code >= 0 {
			result.ExitStatus = &code

			if code != 0 {
				result.ReasonCode = ReasonShellExit
			}
		}
	}
}

var shellTreeKill = func(tree *shellTree, cmd *exec.Cmd) error { return tree.kill(cmd) }

func shellCancel(tree *shellTree, cmd *exec.Cmd, killed, asked *atomic.Bool) func() error {
	return func() error {
		killed.Store(true)
		err := shellTreeKill(tree, cmd)
		asked.Store(err == nil)
		return err
	}
}

func (t *ShellTool) endedBy(ctx context.Context) string {
	switch {
	case errors.Is(context.Cause(ctx), errShellCeiling):
		return fmt.Sprintf("timed out after %s", t.timeout)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "the turn ran out of time before this command finished"
	}
	return "the turn was stopped before this command finished"
}

func withPartial(out, why string) string {
	if strings.TrimRight(out, "\r\n") == "" {
		return "[" + why + " — no exit status; no output]"
	}
	return withStatus(out, why+" — no exit status; output above is partial")
}

func (r *Result) addStatus(status string) {
	body := r.Output[:len(r.Output)-len(r.Trailer)]
	if r.Trailer == "" {
		body = strings.TrimRight(body, "\r\n")
	}
	r.Output = withStatus(r.Output, status)
	r.Trailer = r.Output[len(body):]
}

func (r *Result) addInterrupted(why string, asked bool) {
	r.addPartial(why)
	if note := map[bool]string{true: shellDetachedAsked, false: shellDetachedNote}[asked]; note != "" {
		r.Output += "\n" + note
		r.Trailer += "\n" + note
	}
}

func (r *Result) addPartial(why string) {
	if strings.TrimRight(r.Output, "\r\n") == "" {
		r.Output = withPartial(r.Output, why)
		r.Trailer = r.Output
		return
	}
	r.addStatus(why + " — no exit status; output above is partial")
}

func withStatus(out, status string) string {

	out = strings.TrimRight(out, "\r\n")
	if out == "" {
		return "[" + status + "; no output]"
	}
	return out + "\n[" + status + "]"
}

const shellOutputCap = 256 * 1024

type cappedBuffer struct {
	buf     bytes.Buffer
	cap     int
	dropped int64
}

func (b *cappedBuffer) result() Result {
	result := Result{Output: string(normalizeShellOutput(b.buf.Bytes()))}
	if b.dropped > 0 {
		result.Truncated = true
		result.Trailer = fmt.Sprintf("\n[output capped at %d bytes; %d more bytes were produced and discarded]", b.cap, b.dropped)
		result.Output += result.Trailer
	}
	return result
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.cap - b.buf.Len(); room > 0 {
		if len(p) <= room {
			b.buf.Write(p)
			return len(p), nil
		}
		b.buf.Write(p[:room])
		b.dropped += int64(len(p) - room)
		return len(p), nil
	}
	b.dropped += int64(len(p))
	return len(p), nil
}
