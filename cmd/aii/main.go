package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	_ "time/tzdata"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/tools"
	"github.com/aiii-dot-id/aii-os/internal/vulkancap"
	"github.com/aiii-dot-id/aii-os/internal/workercmd"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr, func(cfg *app.Config) { app.New(cfg).Run() }))
}

func runCLI(args []string, stdout, stderr io.Writer, boot func(*app.Config)) int {

	if code, ok := dispatch(args, stdout, stderr); ok {
		return code
	}

	fs := flag.NewFlagSet("aii", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "Print version and build identity, then exit")
	configPath := fs.String("config", "", "Path to config file (default: config/config.json, or config.json for an identity installed before that move)")

	startDir := fs.String("dir", "", "Identity install directory to run in (default: the current directory)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if *showVersion {
		fmt.Fprintf(stdout, "AII OS v%s (build %s)\n", app.VersionString(), app.BuildIdentity())
		return 0
	}

	if rest := fs.Args(); len(rest) > 0 {
		fmt.Fprintf(stderr, "aii: unrecognized argument %q — not a subcommand; runtime flags start with '-' (e.g. -version for the build identity)\n", rest[0])
		return 2
	}

	if *startDir != "" {
		if err := os.Chdir(*startDir); err != nil {
			fmt.Fprintf(stderr, "cannot enter identity directory %s: %v\n", *startDir, err)
			return 1
		}
	}

	if *startDir == "" && *configPath == "" {
		if cwd, err := os.Getwd(); err == nil && tools.IsRecordedAccountHome(cwd) {
			hasEvidence, evErr := app.HasIdentityEvidenceInDir(cwd)
			if !hasEvidence && evErr == nil {
				fmt.Fprintf(stderr,
					"aii: refusing to start an identity in your account home directory (%s): no identity exists here.\n"+
						"Create a managed identity slot with:\n"+
						"  aii init\n"+
						"Or run in an explicit folder with:\n"+
						"  aii -dir FOLDER\n",
					cwd,
				)
				return 2
			}
		}
	}

	chosenByLayout := *configPath == ""
	if chosenByLayout {
		*configPath = install.ConfigPathIn("")
	}

	app.PutBackConfigIfProgramWentBack(*configPath)
	cfg, err := app.LoadConfig(*configPath)
	if err != nil {

		log.Printf("Config error: %v", err)
		app.RollBackOverRefusedConfig(*configPath)
		return 1
	}
	app.ForgetRefusedStart(*configPath)
	if chosenByLayout {

		cfg.MarkChosenByLayout()
	}

	logsink.Info("boot.start", "AII OS v%s", app.Current())

	boot(cfg)
	return 0
}

func dispatch(args []string, stdout, stderr io.Writer) (code int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	rest := args[1:]
	switch args[0] {
	case "plugin":
		return runPlugin(rest, stdout, stderr), true
	case vulkancap.Subcommand:
		return runVulkanProbe(rest, stdout, stderr), true
	case "_check-shell-wall":
		if runtime.GOOS != "linux" {
			return 0, false
		}
		if len(rest) != 1 {
			fmt.Fprintln(stderr, "shell startup check requires a slot directory")
			return 2, true
		}
		if err := checkSlotShell(rest[0]); err != nil {
			fmt.Fprintln(stderr, "shell startup check:", err)
			return 1, true
		}
		return 0, true
	case "init":
		return runInit(rest, stdout, stderr), true
	case "slots":
		return runSlots(rest, stdout, stderr), true
	case "register":
		return runRegister(rest, stdout, stderr), true
	case "stop":
		return runStop(rest, stdout, stderr), true
	case "unregister":
		return runUnregister(rest, stdout, stderr), true
	case "uninstall":

		return runUninstall(rest, stdout, stderr), true
	case "machine":

		return runMachine(rest, stdout, stderr), true
	case "verify":
		return runVerify(rest, stdout, stderr), true
	case "ledger":

		return runLedger(rest, stdout, stderr), true
	case "work":

		return runWork(rest, stdout, stderr), true
	case "snapshot":

		return runSnapshot(rest, stdout, stderr), true
	case "escrow":

		return runEscrow(rest, stdout, stderr, terminalPassphrase(stderr)), true
	case "memory-score":

		return runMemoryScore(rest, stdout, stderr), true
	case "log":

		return runLog(rest, stdout, stderr), true
	case "dashboard-token":

		return runDashboardToken(rest, stdout, stderr), true
	case "dashboard-port":

		return runDashboardPort(rest, stdout, stderr), true
	case "dashboard-link":

		return runDashboardLink(rest, stdout, stderr), true
	case "dashboard-replace-ca":

		return runDashboardReplaceCA(rest, stdout, stderr), true
	case app.WorkerSubcommand:

		return workercmd.Run(rest), true
	}
	return 0, false
}
