//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func hide(*exec.Cmd) {}

// ownFolder makes dir, a folder in the user's home, the user's to write into. A macOS .pkg runs as root, as
// does anything run with sudo on Linux, and either can leave a folder such as ~/Library/Audio/Plug-Ins/VST3
// or ~/.vst3 owned by root, where this setup, running as the user, could not make FSVR's bundle in it. It
// asks for an administrator once (macOS's own prompt, or pkexec's on Linux), makes dir and gives it, the
// folders made above it and the root-owned one they are in to the user (toOwn). What other vendors put in
// that folder keeps its owner.
func ownFolder(dir string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	fix := toOwn(dir, home, writable)
	if fix == nil {
		return nil
	}
	uid := fmt.Sprint(os.Getuid())
	var c *exec.Cmd
	if runtime.GOOS == "darwin" {
		// the paths go in as arguments and each through quoted form, so no shell or AppleScript quoting here
		c = exec.Command("osascript", append([]string{"-e", "on run argv",
			"-e", `set cmd to "/bin/mkdir -p " & quoted form of item 2 of argv & " && /usr/sbin/chown " & item 1 of argv`,
			"-e", "repeat with p in rest of rest of argv",
			"-e", `set cmd to cmd & " " & quoted form of p`,
			"-e", "end repeat",
			"-e", `do shell script cmd with prompt "Another installer left a plug-in folder owned by the system. FSVR needs an administrator to give it back to you." with administrator privileges`,
			"-e", "end run", uid}, fix...)...)
	} else {
		if _, err := exec.LookPath("pkexec"); err != nil {
			return fmt.Errorf("%s is owned by another user: give it back with sudo chown %s %s", fix[len(fix)-1], uid, fix[len(fix)-1])
		}
		// the paths are the shell's arguments, never part of its script
		c = exec.Command("pkexec", append([]string{"/bin/sh", "-c", `u=$1; shift; mkdir -p "$1" && chown "$u" "$@"`, "sh", uid}, fix...)...)
	}
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%s is not writable, and it could not be made so: %v %s", dir, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// macOS and Linux have no Apps list to join, and delete a running program without fuss.
func addUninstallEntry(string, int64) error { return nil }
func removeUninstallEntry()                 {}
func deleteOnReboot(string)                 {}

// alert shows msg in a native dialog, for when the setup's own window can't open.
func alert(title, msg string) {
	var c *exec.Cmd
	switch _, err := exec.LookPath("zenity"); {
	case runtime.GOOS == "darwin": // the text goes in as arguments, so no AppleScript quoting
		c = exec.Command("osascript", "-e", "on run argv", "-e", "display alert (item 1 of argv) message (item 2 of argv) as critical", "-e", "end run", title, msg)
	case err == nil:
		c = exec.Command("zenity", "--error", "--no-markup", "--title", title, "--text", msg)
	default:
		c = exec.Command("kdialog", "--title", title, "--error", msg)
	}
	c.Stderr = os.Stderr
	c.Run()
}
