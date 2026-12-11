//go:build !linux

package notify

import (
	"os/exec"
	"runtime"
	"strconv"
)

// Send shows a plain notification. Clickable actions on macOS need a signed
// app bundle, so the body carries the instruction instead and the in-terminal
// notice remains the main path.
func Send(title, body string, actions [][2]string, on func(key string)) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	script := "display notification " + strconv.Quote(body+" Run: klaigo open") + " with title " + strconv.Quote(title)
	return exec.Command("osascript", "-e", script).Run()
}
