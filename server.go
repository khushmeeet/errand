package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var web embed.FS

var templates = template.Must(template.ParseFS(web, "web/page.html"))

const (
	maxText = 2000     // bytes in a title or a name; the form stops at 500 characters
	maxBody = 64 << 10 // bytes in a whole form
)

// A problem is a mistake in the request, with words for the person who made it. Any
// other error is a fault of the app, and only the log gets its detail.
type problem struct {
	Status int
	Text   string
}

func (p problem) Error() string { return p.Text }

var (
	noTask = problem{http.StatusNotFound, "That task isn’t there any more."}
	noList = problem{http.StatusNotFound, "That list isn’t there any more."}
	noUndo = problem{http.StatusNotFound, "There is nothing left to undo."}
)

type App struct {
	store *Store
	zone  *time.Location // the server's own, for a browser that doesn't give one
	log   *slog.Logger
	hosts map[string]bool // the names that a request may use for this server
}

// NewApp makes the app. It answers to localhost, to any IP address and to the given names.
func NewApp(store *Store, zone *time.Location, log *slog.Logger, hosts ...string) *App {
	a := &App{store, zone, log, map[string]bool{"localhost": true}}
	for _, h := range hosts {
		a.hosts[hostName(h)] = true
	}
	return a
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.page)
	mux.HandleFunc("GET /static/{file}", a.static)
	mux.HandleFunc("GET /healthz", a.healthz)
	for pattern, do := range map[string]action{
		"POST /tasks":             a.addTask,
		"POST /tasks/{id}":        a.editTask,
		"POST /tasks/{id}/done":   a.setDone,
		"POST /tasks/{id}/delete": a.deleteTask,
		"POST /tasks/clear":       a.clearDone,
		"POST /undo":              a.undo,
		"POST /lists":             a.addList,
		"POST /lists/{id}":        a.renameList,
		"POST /lists/{id}/delete": a.deleteList,
	} {
		mux.HandleFunc(pattern, a.post(do))
	}
	mux.HandleFunc("POST /theme", a.setTheme)
	// There is no sign-in, so another site must not be able to post here through the
	// person's browser.
	return a.checkHost(headers(http.NewCrossOriginProtection().Handler(mux)))
}

// checkHost refuses a request for a name that isn't this server's. Another site can point
// its own name at this machine (DNS rebinding), and the browser then takes Errand for a
// part of that site and lets it read and change everything. An address can't be pointed
// elsewhere, so every address is fine.
func (a *App) checkHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := hostName(r.Host)
		if net.ParseIP(h) == nil && !a.hosts[h] {
			http.Error(w, "Errand doesn't answer to this name. Start it with -hosts to allow one.", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostName gives a host in lower case, without a port, brackets or a final dot.
func hostName(h string) string {
	h = strings.TrimSpace(h)
	if name, _, err := net.SplitHostPort(h); err == nil {
		h = name
	}
	return strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
}

func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// fail answers a request that went wrong.
func (a *App) fail(w http.ResponseWriter, r *http.Request, err error) {
	var p problem
	if !errors.As(err, &p) {
		a.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		p = problem{http.StatusInternalServerError, "Something went wrong in Errand. The log has the detail."}
	}
	a.render(w, r, p.Status, "problem", struct{ Text, Theme string }{p.Text, theme(r)})
}

func (a *App) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name, data); err != nil {
		a.log.Error("render failed", "path", r.URL.Path, "error", err)
		http.Error(w, "Something went wrong in Errand.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(b.Bytes())
}

func (a *App) healthz(w http.ResponseWriter, r *http.Request) {
	if err := a.store.Ping(r.Context()); err != nil {
		a.fail(w, r, err)
		return
	}
	fmt.Fprintln(w, "ok")
}

// static serves the embedded files. The browser asks each time if its copy is current, so
// a new binary shows at once.
func (a *App) static(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	body, err := web.ReadFile("web/" + name)
	if err != nil || path.Ext(name) == ".html" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(body)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

/* ---------- The address ---------- */

// A view is what the address says to show. Forms carry it in their own address, so that
// the answer can lead back to it.
type view struct {
	List int64  // 0 for All tasks
	Show string // open, done or all
	Edit int64  // the task being edited
	Undo int64  // the moment of the deletion that can be undone
}

func readView(q url.Values) (view, error) {
	v := view{Show: "open"}
	if s := q.Get("list"); s != "" {
		var err error
		if v.List, err = readID(s, noList); err != nil {
			return v, err
		}
	}
	if s := q.Get("show"); s == "done" || s == "all" {
		v.Show = s
	}
	v.Edit, _ = strconv.ParseInt(q.Get("edit"), 10, 64)
	v.Undo, _ = strconv.ParseInt(q.Get("undo"), 10, 64)
	return v, nil
}

func readID(s string, missing problem) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, missing
	}
	return id, nil
}

// at gives the address of a path with this view.
func (v view) at(path string) string {
	q := url.Values{}
	if v.List != 0 {
		q.Set("list", strconv.FormatInt(v.List, 10))
	}
	if v.Show != "open" {
		q.Set("show", v.Show)
	}
	if v.Edit != 0 {
		q.Set("edit", strconv.FormatInt(v.Edit, 10))
	}
	if v.Undo != 0 {
		q.Set("undo", strconv.FormatInt(v.Undo, 10))
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

/* ---------- Actions ---------- */

// An action does what a form asks, and gives the view to show next. It starts from the
// view the person was on, without the edit and the Undo notice: both last until the next
// action.
type action func(r *http.Request, v view) (view, error)

func (a *App) post(do action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		if err := r.ParseForm(); err != nil {
			a.fail(w, r, problem{http.StatusBadRequest, "That form couldn’t be read."})
			return
		}
		v, err := readView(r.URL.Query())
		if err == nil {
			v.Edit, v.Undo = 0, 0
			v, err = do(r, v)
		}
		if err != nil {
			a.fail(w, r, err)
			return
		}
		http.Redirect(w, r, v.at("/"), http.StatusSeeOther)
	}
}

func (a *App) addTask(r *http.Request, v view) (view, error) {
	title, due, err := taskFields(r)
	if err != nil {
		return v, err
	}
	if v.Show == "done" {
		v.Show = "open" // where the new task is in sight
	}
	return v, a.store.AddTask(r.Context(), v.List, title, due)
}

func (a *App) editTask(r *http.Request, v view) (view, error) {
	id, err := readID(r.PathValue("id"), noTask)
	if err != nil {
		return v, err
	}
	title, due, err := taskFields(r)
	if err != nil {
		return v, err
	}
	list, err := readID(r.PostForm.Get("list_id"), noList)
	if err != nil {
		return v, err
	}
	return v, a.store.EditTask(r.Context(), id, list, title, due)
}

func (a *App) setDone(r *http.Request, v view) (view, error) {
	id, err := readID(r.PathValue("id"), noTask)
	if err != nil {
		return v, err
	}
	done := r.PostForm.Get("done")
	if done != "0" && done != "1" {
		return v, problem{http.StatusBadRequest, "A task is either done or not."}
	}
	return v, a.store.SetDone(r.Context(), id, done == "1")
}

func (a *App) deleteTask(r *http.Request, v view) (view, error) {
	id, err := readID(r.PathValue("id"), noTask)
	if err != nil {
		return v, err
	}
	v.Undo, err = a.store.DeleteTask(r.Context(), id)
	return v, err
}

func (a *App) clearDone(r *http.Request, v view) (view, error) {
	var err error
	v.Undo, err = a.store.ClearDone(r.Context(), v.List)
	return v, err
}

func (a *App) undo(r *http.Request, v view) (view, error) {
	at, err := strconv.ParseInt(r.PostForm.Get("at"), 10, 64)
	if err != nil {
		return v, problem{http.StatusBadRequest, "That isn’t something to undo."}
	}
	return v, a.store.Undo(r.Context(), at)
}

func (a *App) addList(r *http.Request, v view) (view, error) {
	name, err := cleanText(r.PostForm.Get("name"), "A list needs a name.")
	if err != nil {
		return v, err
	}
	id, err := a.store.AddList(r.Context(), name)
	return view{List: id, Show: "open"}, err
}

func (a *App) renameList(r *http.Request, v view) (view, error) {
	id, err := readID(r.PathValue("id"), noList)
	if err != nil {
		return v, err
	}
	name, err := cleanText(r.PostForm.Get("name"), "A list needs a name.")
	if err != nil {
		return v, err
	}
	return v, a.store.RenameList(r.Context(), id, name)
}

func (a *App) deleteList(r *http.Request, v view) (view, error) {
	id, err := readID(r.PathValue("id"), noList)
	if err != nil {
		return v, err
	}
	if v.List == id {
		v = view{Show: "open"}
	}
	return v, a.store.DeleteList(r.Context(), id)
}

func taskFields(r *http.Request) (title, due string, err error) {
	if title, err = cleanText(r.PostForm.Get("title"), "A task needs a title."); err != nil {
		return "", "", err
	}
	if due = r.PostForm.Get("due"); due != "" {
		if _, err := time.Parse(time.DateOnly, due); err != nil {
			return "", "", problem{http.StatusBadRequest, "That due date isn’t a date."}
		}
	}
	return title, due, nil
}

// cleanText removes extra spaces, and refuses text that is empty or too long.
func cleanText(s, empty string) (string, error) {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "\uFFFD")), " ")
	if s == "" {
		return "", problem{http.StatusBadRequest, empty}
	}
	if len(s) > maxText {
		return "", problem{http.StatusBadRequest, "That text is too long."}
	}
	return s, nil
}

/* ---------- The theme ---------- */

// theme gives the person's choice, light or dark. Until there is one it is system, which
// follows the device. It is a cookie, so each device has its own, and the page comes in the right colours at once.
func theme(r *http.Request) string {
	if c, err := r.Cookie("theme"); err == nil && (c.Value == "light" || c.Value == "dark") {
		return c.Value
	}
	return "system"
}

func keepTheme(w http.ResponseWriter, theme string) {
	http.SetCookie(w, &http.Cookie{Name: "theme", Value: theme, Path: "/", MaxAge: 365 * 24 * 60 * 60,
		HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

// setTheme isn't an action: it leaves the edit and the Undo notice where they are.
func (a *App) setTheme(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	v, err := readView(r.URL.Query())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	switch t := r.PostFormValue("theme"); t {
	case "light", "dark":
		keepTheme(w, t)
		http.Redirect(w, r, v.at("/"), http.StatusSeeOther)
	default:
		a.fail(w, r, problem{http.StatusBadRequest, "The theme is light or dark."})
	}
}

/* ---------- The page ---------- */

type page struct {
	View  view
	Theme string
	Zone  string // as the browser gave it, for app.js to compare
	Today string

	Lists   []List
	List    *List // nil for All tasks
	AddTo   List  // where a new task goes
	Open    int
	Done    int
	Tasks   []row
	Deleted string // what the Undo notice says
}

type row struct {
	Task
	List    List
	Label   string // when it is due, or when it was done
	Class   string // the colour of the label
	Editing bool
}

func (a *App) page(w http.ResponseWriter, r *http.Request) {
	v, err := readView(r.URL.Query())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	p := page{View: v, Theme: theme(r)}
	if p.Theme != "system" {
		keepTheme(w, p.Theme) // for another year
	}
	zone := a.zone
	if c, err := r.Cookie("tz"); err == nil && c.Value != "" {
		p.Zone = c.Value
		if z, err := time.LoadLocation(c.Value); err == nil {
			zone = z
		}
	}
	today := day(a.store.now().In(zone))
	p.Today = today.Format(time.DateOnly)

	if p.Lists, err = a.store.Lists(r.Context()); err != nil {
		a.fail(w, r, err)
		return
	}
	byID := map[int64]List{}
	for _, l := range p.Lists {
		byID[l.ID] = l
		if v.List == 0 {
			p.Open += l.Open
			p.Done += l.Done
		}
	}
	p.AddTo = p.Lists[0]
	if v.List != 0 {
		l, ok := byID[v.List]
		if !ok {
			a.fail(w, r, noList)
			return
		}
		p.List, p.AddTo, p.Open, p.Done = &l, l, l.Open, l.Done
	}

	tasks, err := a.store.Tasks(r.Context(), v.List, v.Show)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	for _, t := range tasks {
		label, class := labelFor(t, today, zone)
		p.Tasks = append(p.Tasks, row{t, byID[t.ListID], label, class, t.ID == v.Edit})
	}

	if v.Undo != 0 {
		deleted, err := a.store.Deleted(r.Context(), v.Undo)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		if len(deleted) == 1 {
			p.Deleted = "Deleted “" + deleted[0].Title + "”"
		} else if len(deleted) > 1 {
			p.Deleted = fmt.Sprintf("Deleted %d tasks", len(deleted))
		}
	}
	a.render(w, r, http.StatusOK, "page", p)
}

func labelFor(t Task, today time.Time, zone *time.Location) (label, class string) {
	if t.DoneAt > 0 {
		return doneLabel(day(time.Unix(t.DoneAt, 0).In(zone)), today), "muted"
	}
	due, err := time.Parse(time.DateOnly, t.Due)
	if err != nil {
		return "", "" // no due date
	}
	switch n := daysFrom(today, due); {
	case n < 0:
		class = "label label-important"
	case n == 0:
		class = "label label-warning"
	default:
		class = "muted"
	}
	return dueLabel(due, today), class
}

// Post gives the address for a form on this page: a path, with the view to come back to.
func (p page) Post(format string, args ...any) string {
	v := p.View
	v.Edit, v.Undo = 0, 0
	return v.at(fmt.Sprintf(format, args...))
}

// ThemeURL keeps the whole view, with an edit or an Undo notice.
func (p page) ThemeURL() string { return p.View.at("/theme") }

func (p page) ListURL(id int64) string { return view{List: id, Show: "open"}.at("/") }

func (p page) ShowURL(show string) string { return view{List: p.View.List, Show: show}.at("/") }

func (p page) EditURL(id int64) string {
	return view{List: p.View.List, Show: p.View.Show, Edit: id}.at("/")
}

func (p page) Name() string {
	if p.List == nil {
		return "All tasks"
	}
	return p.List.Name
}

func (p page) AllOpen() (n int) {
	for _, l := range p.Lists {
		n += l.Open
	}
	return n
}

// Total is the length of the progress bar, which can't be 0.
func (p page) Total() int { return max(p.Open+p.Done, 1) }

// CanDelete says if the list on this page may be deleted.
func (p page) CanDelete() bool { return p.List != nil && p.Open+p.Done == 0 && len(p.Lists) > 1 }

// Dot picks one of six colours for a list.
func (l List) Dot() int64 { return (l.ID - 1) % 6 }
