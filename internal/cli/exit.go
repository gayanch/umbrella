package cli

// Exit codes as specified in docs/cli.md. Scripts must be able to distinguish
// "Umbrella stopped itself on purpose" (2, 4) from an ordinary failure (1).
const (
	ExitOK         = 0   // success
	ExitError      = 1   // general runtime error
	ExitGate       = 2   // blocked by a gate verdict, or user declined a gate-warn prompt
	ExitConfig     = 3   // invalid configuration
	ExitHookFail   = 4   // hook execution failure while gating (unreachable, timeout, invalid report)
	ExitBuildFail  = 5   // build failure (makepkg exited non-zero)
	ExitUnresolved = 6   // unresolvable dependencies
	ExitInterrupt  = 130 // interrupted (SIGINT)
)
