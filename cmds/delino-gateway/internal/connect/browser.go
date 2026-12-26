// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"runtime"
)

// BrowserAvailable reports whether the person at this computer can see a page
// that this process opens.
func BrowserAvailable() bool {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	switch runtime.GOOS {
	case "darwin", "windows":
		return true
	}
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// OpenBrowser opens one page of the local form or an HTTPS page. It does not
// wait for the browser.
func OpenBrowser(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == loopback) {
		return errors.New("this address cannot open in a browser")
	}
	name, args := "xdg-open", []string{u.String()}
	switch runtime.GOOS {
	case "darwin":
		name = "open"
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", u.String()}
	}
	// The command inherits no stream, so its output cannot mix with a result.
	command := exec.Command(name, args...)
	if err := command.Start(); err != nil {
		return errors.New("could not open the browser")
	}
	go func() { _ = command.Wait() }()
	return nil
}
