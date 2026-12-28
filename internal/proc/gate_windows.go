package proc

import "os/exec"

// Gate does nothing on Windows: the command starts right away. A process cannot
// be handed a pipe to wait on the way it can on unix, so if effectdiff dies
// between the start and the registration the command keeps running.
func Gate(*exec.Cmd) (open, release func(), err error) {
	return func() {}, func() {}, nil
}
