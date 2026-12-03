package main

// The app is the front end; a backend is whatever runs the resolver's programs:
//
//   - supervisor (backend_supervisor.go): the app runs them itself and they stop with it.
//     Windows, and Linux with -standalone (tests).
//   - systemd (backend_systemd_linux.go): the user units in linux/systemd-user run them; the app
//     only shows and controls them, and closing it changes nothing. Linux default.
//
// The page, the alerts and the App card only talk to this interface.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"vrvr/dash"
)

type backend interface {
	dash.Host
	// Kind is "supervisor" or "systemd" (the page shows controls to match).
	Kind() string
	// Paths are the files the dashboard reads directly.
	Paths() dash.Paths
	// Run does the background work while the app is open (setup, supervision, update checks)
	// and returns when ctx ends.
	Run(ctx context.Context)
	// Shutdown: the app is quitting.
	Shutdown()
	// Services lists the programs or units with their state.
	Services() []service
	// Control starts, stops or restarts one service ("start" | "stop" | "restart"), or all
	// controllable ones with id "all"; it says what it did.
	Control(id, op string) (string, error)
	// Update starts a dependency update and says what happens next.
	Update() string
	// Phase is the one-line status (setup progress, last update result).
	Phase() string
	// Versions of the dependencies.
	Versions() map[string]string
	// OpenLogs shows the logs (opens the folder, or says where they are).
	OpenLogs() (string, error)
}

type service struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	State    string `json:"state"` // running | starting | stopping | stopped | failed | waiting | active (path/timer units)
	Since    string `json:"since"`
	Restarts int    `json:"restarts,omitempty"`
	Control  bool   `json:"control"` // Start/Stop/Restart allowed from the page
}

// setupper: a backend with Set up / Repair (Linux systemd, setup_linux.go).
type setupper interface {
	SetupInfo() map[string]any
	SetupPlan() any
	SetupApply() string
	RemovePlan() any
	RemoveApply() string
}

// info is the "app" object in /api/status.
func info(b backend) any {
	out := map[string]any{
		"version": version,
		"backend": b.Kind(),
		"phase":   b.Phase(),
		"procs":   b.Services(),
		"deps":    b.Versions(),
		"release": updateInfo(b.Paths().State),
	}
	if su, ok := b.(setupper); ok {
		out["setup"] = su.SetupInfo()
	}
	return out
}

// focusWindow brings the app's window to the front; false when there is none (browser mode).
// Set by the window code.
var focusWindow = func() bool { return false }

// handleApp serves the App card's buttons: {"action": "update" | "restart" | "logs" |
// "check-app-update" | "open-release"},
// {"action": "setup-plan"} (JSON list of changes) and {"action": "setup-apply"},
// {"action": "report-save", "text": …} and {"action": "report-issue", "title": …, "text": …}
// (report.go), {"action": "proton-fixes"} (JSON list) and {"action": "proton-fix", "service": id}, or
// {"action": "start" | "stop" | "restart", "service": id}; and {"action": "focus"} from a
// second launch of the app (main.go).
func handleApp(b backend) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !dash.SameOrigin(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req struct{ Action, Service, Title, Text string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var msg string
		var err error
		switch req.Action {
		case "update":
			msg = b.Update()
		case "check-app-update":
			msg = updateMessage(checkUpdate(r.Context(), b.Paths().State, true))
		case "open-release":
			s := loadUpdate(b.Paths().State)
			if s.URL == "" {
				http.Error(w, "no release known yet", http.StatusConflict)
				return
			}
			err = openURL(s.URL)
			msg = "opened " + s.URL
		case "logs":
			msg, err = b.OpenLogs()
		case "report-save":
			msg, err = saveReport(req.Text)
		case "report-issue":
			msg, err = openIssue(req.Title, req.Text)
		case "focus":
			if !focusWindow() {
				http.Error(w, "no window", http.StatusConflict)
				return
			}
			msg = "focused"
		case "remove-plan", "remove-apply":
			su, ok := b.(setupper)
			if !ok {
				http.Error(w, "Remove is only in the Linux app", http.StatusBadRequest)
				return
			}
			if req.Action == "remove-apply" {
				msg = su.RemoveApply()
				break
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(su.RemovePlan())
			return
		case "setup-plan", "setup-apply":
			su, ok := b.(setupper)
			if !ok {
				http.Error(w, "Set up is only in the Linux app", http.StatusBadRequest)
				return
			}
			if req.Action == "setup-apply" {
				msg = su.SetupApply()
				break
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(su.SetupPlan())
			return
		case "proton-fixes":
			fixes, err := protonFixes()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(fixes)
			return
		case "proton-fix":
			msg, err = applyProtonFix(req.Service) // the fix's id
		case "start", "stop", "restart":
			id := req.Service
			if id == "" {
				id = "all"
			}
			msg, err = b.Control(id, req.Action)
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		io.WriteString(w, msg)
	}
}
