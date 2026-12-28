//go:build unix

package proc

import (
	"os"
	"os/exec"
)

// The child waits for a line on descriptor 3 and then becomes the command, with
// the same process id and group. End of file means that effectdiff is gone. The
// read is in a subshell so that no variable of the command is overwritten.
const gateScript = `(read -r line <&3) || exit 1; exec 3<&-; exec "$@"`

// Gate holds cmd back after Start until open is called, so that its process
// group can be registered for cleanup before it does anything. release frees
// the pipe, a command that was not opened by then exits without running. cmd
// must not have extra files.
func Gate(cmd *exec.Cmd) (open, release func(), err error) {
	if cmd.Err != nil {
		return nil, nil, cmd.Err
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		return nil, nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	cmd.Args = append([]string{sh, "-c", gateScript, "sh", cmd.Path}, cmd.Args[1:]...)
	cmd.Path = sh
	cmd.ExtraFiles = []*os.File{r}
	// A failed write shows as a command that did not run.
	open = func() { _, _ = w.WriteString("\n") }
	release = func() {
		_ = w.Close()
		_ = r.Close()
	}
	return open, release, nil
}
