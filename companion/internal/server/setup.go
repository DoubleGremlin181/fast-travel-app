package server

import (
	"context"
	"crypto/subtle"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"time"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/update"
)

var setupTmpl = template.Must(template.New("setup").Parse(setupHTML))

type setupClient struct {
	Name, Origin, PairedAt string
}

type setupData struct {
	Unlocked   bool
	Key        string
	Name       string
	Version    string
	Port       int
	Indexer    string
	Code       string
	CodeUntil  string
	Clients    []setupClient
	Autostart  bool
	KnowsStart bool
	CanUpdate  bool
	Available  string
	CanStop    bool
	CanRemove  bool
	Notice     string
}

// keyOK reports whether the request carries the setup key. Without a
// configured key nothing is unlocked.
func (s *Server) keyOK(r *http.Request) bool {
	k := r.FormValue("k")
	return s.deps.SetupKey != "" && subtle.ConstantTimeCompare([]byte(k), []byte(s.deps.SetupKey)) == 1
}

// handleSetup serves GET /setup.
//
// With the setup key (the companion opens the page with it) the page opens a
// pairing window, shows its code, lists paired browsers and offers the
// lifecycle controls. Without the key it shows no state at all, only how to
// get here properly — so a web page, another extension or another local user
// fetching /setup learns nothing.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")

	data := setupData{Name: s.deps.Name, Version: s.deps.Version}
	if s.keyOK(r) {
		data.Unlocked = true
		data.Key = s.deps.SetupKey
		data.Port = s.deps.Port
		data.Notice = r.URL.Query().Get("done")
		if d := s.deps.Registry.Default(); d != nil {
			data.Indexer = d.Name()
		}
		if code, until, err := s.deps.Pairing.OpenPairingWindow(pairingWindow); err == nil {
			data.Code = code
			data.CodeUntil = until.Local().Format("15:04")
		}
		for _, c := range s.deps.Pairing.Clients() {
			name := c.Name
			if name == "" {
				name = "Browser extension"
			}
			data.Clients = append(data.Clients, setupClient{
				Name:     name,
				Origin:   c.Origin,
				PairedAt: time.UnixMilli(c.PairedAt).Local().Format("2 Jan 2006 15:04"),
			})
		}
		if s.deps.Autostart != nil {
			data.KnowsStart = true
			data.Autostart = s.deps.Autostart()
		}
		data.CanUpdate = s.deps.CheckUpdate != nil && s.deps.InstallUpdate != nil
		s.updateMu.Lock()
		data.Available = s.available
		s.updateMu.Unlock()
		data.CanStop = s.deps.Stop != nil
		data.CanRemove = s.deps.Uninstall != nil
	}
	if err := setupTmpl.Execute(w, data); err != nil {
		fmt.Fprintf(w, "<!-- template error -->")
	}
}

// setupAction wraps a POST from the setup page: it requires the key, runs fn,
// and sends the browser back to the page with a short notice.
//
// result, when given, is read after fn and replaces notice — for actions whose
// message depends on what happened.
func (s *Server) setupAction(w http.ResponseWriter, r *http.Request, notice string, fn func(), result ...*string) {
	if !s.keyOK(r) {
		http.Error(w, "This page has expired. Start Fast Travel Companion again to reopen it.", http.StatusForbidden)
		return
	}
	fn()
	if len(result) > 0 && result[0] != nil {
		notice = *result[0]
	}
	http.Redirect(w, r, "/setup?k="+url.QueryEscape(s.deps.SetupKey)+"&done="+url.QueryEscape(notice), http.StatusSeeOther)
}

func (s *Server) handleSetupRevoke(w http.ResponseWriter, r *http.Request) {
	origin := r.FormValue("origin")
	s.setupAction(w, r, "Browser removed.", func() { _ = s.deps.Pairing.Revoke(origin) })
}

// handleSetupCheckUpdate asks GitHub for the newest companion release. This
// and handleSetupUpdate are the only things that make the companion use the
// internet, and only on the user's click.
func (s *Server) handleSetupCheckUpdate(w http.ResponseWriter, r *http.Request) {
	if s.deps.CheckUpdate == nil {
		http.NotFound(w, r)
		return
	}
	notice := ""
	s.setupAction(w, r, "", func() {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		latest, err := s.deps.CheckUpdate(ctx)
		s.updateMu.Lock()
		defer s.updateMu.Unlock()
		switch {
		case err != nil:
			notice = "Could not check for updates. Are you online?"
		case update.Compare(latest, s.deps.Version) > 0:
			s.available = latest
			notice = "Version " + latest + " is available."
		default:
			s.available = ""
			notice = "You have the latest version."
		}
	}, &notice)
}

// handleSetupUpdate installs the version found by the last check.
func (s *Server) handleSetupUpdate(w http.ResponseWriter, r *http.Request) {
	if s.deps.InstallUpdate == nil {
		http.NotFound(w, r)
		return
	}
	if !s.keyOK(r) {
		http.Error(w, "This page has expired.", http.StatusForbidden)
		return
	}
	s.updateMu.Lock()
	version := s.available
	s.updateMu.Unlock()
	if version == "" {
		http.Redirect(w, r, "/setup?k="+url.QueryEscape(s.deps.SetupKey)+"&done="+url.QueryEscape("Check for updates first."), http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if err := s.deps.InstallUpdate(ctx, version); err != nil {
		http.Redirect(w, r, "/setup?k="+url.QueryEscape(s.deps.SetupKey)+"&done="+url.QueryEscape("Update failed: "+err.Error()), http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, goodbyeHTML("Updated to version "+version+".", "Fast Travel Companion is restarting. Your connected browsers stay connected; run the program again to reopen this page."))
}

func (s *Server) handleSetupStop(w http.ResponseWriter, r *http.Request) {
	if s.deps.Stop == nil {
		http.NotFound(w, r)
		return
	}
	if !s.keyOK(r) {
		http.Error(w, "This page has expired.", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, goodbyeHTML("Fast Travel Companion has stopped.", "It will start again the next time you log in, or when you run it."))
	go s.deps.Stop()
}

func (s *Server) handleSetupUninstall(w http.ResponseWriter, r *http.Request) {
	if s.deps.Uninstall == nil {
		http.NotFound(w, r)
		return
	}
	if !s.keyOK(r) {
		http.Error(w, "This page has expired.", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, goodbyeHTML("Fast Travel Companion has been removed from startup and stopped.", "Its settings and pairings were deleted. You can now delete the program file."))
	go s.deps.Uninstall()
}

func goodbyeHTML(title, detail string) string {
	return `<!DOCTYPE html><html lang="en"><meta charset="UTF-8"><title>Fast Travel Companion</title>` +
		`<body style="font-family:system-ui,sans-serif;max-width:520px;margin:3rem auto;padding:0 1.25rem">` +
		`<h1 style="font-size:1.3rem">` + template.HTMLEscapeString(title) + `</h1><p>` + template.HTMLEscapeString(detail) + `</p></body></html>`
}

// setupHTML has no scripts and no external assets (see the CSP above).
const setupHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>Fast Travel Companion</title>
  <style>
    *, *::before, *::after { box-sizing: border-box; }
    body { font-family: system-ui, -apple-system, sans-serif; max-width: 560px; margin: 2.5rem auto; padding: 0 1.25rem; color: #1a1a1a; background: #f9fafb; line-height: 1.45; }
    h1 { font-size: 1.35rem; margin: 0 0 .25rem; }
    h2 { font-size: 1rem; margin: 0 0 .6rem; }
    .sub { color: #6b7280; font-size: .85rem; margin: 0 0 1.25rem; }
    .card { background: #fff; border: 1px solid #e5e7eb; border-radius: 8px; padding: 1.1rem 1.4rem; margin-bottom: 1rem; }
    .code { font: 700 2.4rem/1 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; letter-spacing: .35rem; margin: .6rem 0 .4rem; user-select: all; }
    .meta { font-size: .85rem; color: #6b7280; margin: .3rem 0 0; }
    .notice { background: #d1fae5; color: #065f46; border-radius: 6px; padding: .5rem .8rem; margin-bottom: 1rem; font-size: .9rem; }
    ol { padding-left: 1.3rem; margin: .4rem 0 0; } li { margin-bottom: .3rem; font-size: .92rem; }
    table { width: 100%; border-collapse: collapse; font-size: .9rem; }
    td { padding: .45rem 0; border-top: 1px solid #f0f1f3; vertical-align: middle; }
    td small { color: #6b7280; display: block; word-break: break-all; }
    form { display: inline; margin: 0; }
    button { padding: .4rem .9rem; border: 1px solid #d1d5db; border-radius: 6px; background: #fff; color: #1a1a1a; font-size: .88rem; cursor: pointer; }
    button:hover { background: #f3f4f6; }
    button.danger { color: #b91c1c; border-color: #fca5a5; }
    details { margin-top: .7rem; font-size: .9rem; } summary { cursor: pointer; color: #6b7280; }
    @media (prefers-color-scheme: dark) {
      body { background: #111315; color: #e7e9ec; } .card { background: #1a1d20; border-color: #2c3136; }
      td { border-color: #2c3136; } button { background: #1a1d20; color: #e7e9ec; border-color: #3a4047; } button:hover { background: #24282c; }
      .notice { background: #064e3b; color: #a7f3d0; } .meta, .sub, td small, summary { color: #9aa1a9; }
    }
  </style>
</head>
<body>
  <h1>Fast Travel Companion</h1>
{{if not .Unlocked}}
  <p class="sub">{{.Name}}</p>
  <div class="card">
    <h2>Open this page from the companion</h2>
    <p>For your security, setup and pairing are only available when the companion opens this page itself.</p>
    <p><strong>Start Fast Travel Companion again</strong> (run the program you downloaded). It is already running, so that just opens this page with access.</p>
  </div>
{{else}}
  <p class="sub">Running on 127.0.0.1:{{.Port}} · version {{.Version}}{{if .Indexer}} · searching with {{.Indexer}}{{end}}</p>
  {{if .Notice}}<div class="notice">{{.Notice}}</div>{{end}}

  <div class="card">
    <h2>Connect a browser</h2>
    {{if .Code}}
    <ol>
      <li>In the Fast Travel extension, open <strong>Settings → Local Search</strong>.</li>
      <li>Enter this code and click <strong>Pair</strong>:</li>
    </ol>
    <div class="code">{{.Code}}</div>
    <p class="meta">Valid until {{.CodeUntil}}, for one browser. Reload this page for a new code.</p>
    {{else}}
    <p>Could not create a pairing code. Reload this page.</p>
    {{end}}
  </div>

  <div class="card">
    <h2>Connected browsers</h2>
    {{if .Clients}}
    <table>
      {{range .Clients}}
      <tr>
        <td>{{.Name}}<small>{{.Origin}} · since {{.PairedAt}}</small></td>
        <td style="text-align:right">
          <form method="post" action="/setup/revoke">
            <input type="hidden" name="k" value="{{$.Key}}">
            <input type="hidden" name="origin" value="{{.Origin}}">
            <button type="submit">Remove</button>
          </form>
        </td>
      </tr>
      {{end}}
    </table>
    {{else}}
    <p class="meta">None yet.</p>
    {{end}}
  </div>

  <div class="card">
    <h2>What this program does</h2>
    <ul style="padding-left:1.2rem;margin:.2rem 0 0;font-size:.92rem">
      <li>Answers file searches from the browsers listed above, using your system's file index. It listens only on this computer, and only goes online when you click an update button below.</li>
      <li>Opens a file with its default app when you pick it in the results. Programs and scripts are shown in their folder instead of being run.</li>
      {{if .KnowsStart}}<li>{{if .Autostart}}Starts automatically when you log in.{{else}}Does not start automatically; run it again after a restart.{{end}}</li>{{end}}
    </ul>
    {{if .CanUpdate}}
    <p style="margin:.8rem 0 0">
      {{if .Available}}
      <form method="post" action="/setup/update"><input type="hidden" name="k" value="{{.Key}}"><button type="submit">Install version {{.Available}}</button></form>
      <span class="meta">Downloads it from GitHub, checks it, and restarts.</span>
      {{else}}
      <form method="post" action="/setup/check-update"><input type="hidden" name="k" value="{{.Key}}"><button type="submit">Check for updates</button></form>
      <span class="meta">Asks GitHub for the newest version. The companion does not check by itself.</span>
      {{end}}
    </p>
    {{end}}
    {{if or .CanStop .CanRemove}}
    <details>
      <summary>Stop or remove</summary>
      <p style="margin:.6rem 0">
        {{if .CanStop}}<form method="post" action="/setup/stop"><input type="hidden" name="k" value="{{.Key}}"><button type="submit">Stop until next login</button></form>{{end}}
        {{if .CanRemove}}<form method="post" action="/setup/uninstall"><input type="hidden" name="k" value="{{.Key}}"><button type="submit" class="danger">Remove from startup, forget pairings and stop</button></form>{{end}}
      </p>
    </details>
    {{end}}
  </div>
{{end}}
</body>
</html>`
