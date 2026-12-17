package platform

import (
	"regexp"
	"strings"
)

// ClientState represents the runtime & login state of the local Xingyun desktop client.
type ClientState string

const (
	ClientNotInstalled ClientState = "not_installed"
	ClientNotRunning   ClientState = "not_running"
	ClientNotLoggedIn  ClientState = "not_logged_in"
	ClientLoggedIn     ClientState = "logged_in"
)

// ClientStatus reports whether Xingyun is installed, running, and signed in.
type ClientStatus struct {
	State        ClientState `json:"state"`
	Installed    bool        `json:"installed"`
	Running      bool        `json:"running"`
	LoggedIn     bool        `json:"loggedIn"`
	PID          int         `json:"pid,omitempty"`
	AppPath      string      `json:"appPath,omitempty"`
	OpenDBs      int         `json:"openDbs,omitempty"`
	OpenDBsKnown bool        `json:"openDbsKnown,omitempty"`
	Message      string      `json:"message"`
}

var openChatDBRe = regexp.MustCompile(`(?i)[/\\](?:profiles|saas)[/\\][^/\\]+[/\\]messages\d*[/\\](?:info|session)\.db(?:-wal|-shm)?$`)

// countOpenChatDBs counts unique active chat databases (Info.db / Session.db) from `lsof -Fn` output.
// Before QR login completes, UniWeCom only opens global/device config files and has zero profile chat DBs open.
func countOpenChatDBs(lsofOutput string) int {
	seen := make(map[string]struct{})
	for _, line := range strings.Split(lsofOutput, "\n") {
		if len(line) < 2 || line[0] != 'n' {
			continue
		}
		p := strings.TrimSpace(line[1:])
		if !openChatDBRe.MatchString(p) {
			continue
		}
		norm := strings.ToLower(p)
		norm = strings.TrimSuffix(norm, "-wal")
		norm = strings.TrimSuffix(norm, "-shm")
		seen[norm] = struct{}{}
	}
	return len(seen)
}
