What launchctl print answered for one disposable LaunchAgent (/bin/sleep 600,
RunAtLoad false) in the gui domain, on macOS 27.2.1, arm64, 2026-11-22:

  absent.txt       before bootstrap, and again after bootout (exit 113)
  not-running.txt  bootstrapped, never started (exit 0)
  running.txt      after kickstart (exit 0)

Captured byte for byte, except three values that name one machine, replaced
everywhere they appear:

  the job's label                   -> com.example.capture
  the account's /var/folders path   -> /private/var/folders/XX/XXXXXXXXXXXXXXXXXXXXXXXXXXXX/T/
  the SSH agent socket's folder     -> com.apple.launchd.XXXXXXXXXX
