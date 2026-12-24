package main

import (
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The rule numbers in these tests are those of the product spec.

var california, _ = time.LoadLocation("America/Los_Angeles")

// 9 pm on Tuesday in California, when it is already Wednesday in UTC.
var tuesday = time.Date(2026, 12, 22, 21, 0, 0, 0, california)

// A client talks to the app as a browser would, and stays on the page it was led to.
type client struct {
	t    *testing.T
	path string // of the database
	now  time.Time
	srv  *httptest.Server
	http *http.Client
	stop func()

	status int
	at     string // the address, after any redirect
	body   string
}

func start(t *testing.T) *client {
	c := &client{t: t, path: filepath.Join(t.TempDir(), "errand 100%?.db"), now: tuesday}
	jar, _ := cookiejar.New(nil)
	c.http = &http.Client{Jar: jar}
	c.open()
	t.Cleanup(func() { c.stop() })
	return c
}

func (c *client) open() {
	c.t.Helper()
	store, err := OpenStore(c.path, func() time.Time { return c.now })
	if err != nil {
		c.t.Fatal(err)
	}
	c.srv = httptest.NewServer(NewApp(store, california, slog.New(slog.DiscardHandler)).Handler())
	c.stop = func() { c.srv.Close(); store.Close() }
}

func (c *client) restart() {
	c.t.Helper()
	c.stop()
	c.open()
}

func (c *client) do(req *http.Request) {
	c.t.Helper()
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	c.status, c.at, c.body = res.StatusCode, res.Request.URL.RequestURI(), string(b)
}

func (c *client) get(path string) {
	c.t.Helper()
	req, _ := http.NewRequest("GET", c.srv.URL+path, nil)
	c.do(req)
}

// post sends a form, given as name, value, name, value.
func (c *client) post(path string, fields ...string) {
	c.t.Helper()
	form := url.Values{}
	for i := 0; i < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}
	req, _ := http.NewRequest("POST", c.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c.do(req)
}

func (c *client) wantStatus(status int) {
	c.t.Helper()
	if c.status != status {
		c.t.Fatalf("status %d, want %d, at %s:\n%s", c.status, status, c.at, c.body)
	}
}

func (c *client) wantAt(at string) {
	c.t.Helper()
	c.wantStatus(200)
	if c.at != at {
		c.t.Fatalf("at %s, want %s", c.at, at)
	}
}

func (c *client) has(parts ...string) {
	c.t.Helper()
	for _, s := range parts {
		if !strings.Contains(c.body, s) {
			c.t.Fatalf("%q is not on %s:\n%s", s, c.at, c.body)
		}
	}
}

func (c *client) hasNot(parts ...string) {
	c.t.Helper()
	for _, s := range parts {
		if strings.Contains(c.body, s) {
			c.t.Fatalf("%q is on %s:\n%s", s, c.at, c.body)
		}
	}
}

var (
	rowRE   = regexp.MustCompile(`(?s)<span class="name">(.*?)</span>.*?</li>`)
	labelRE = regexp.MustCompile(`<span class="when [^"]*">(.*?)</span>`)
)

// tasks gives the rows on the page, each as "title | label".
func (c *client) tasks() []string {
	var rows []string
	for _, m := range rowRE.FindAllStringSubmatch(c.body, -1) {
		row := html.UnescapeString(m[1])
		if l := labelRE.FindStringSubmatch(m[0]); l != nil {
			row += " | " + html.UnescapeString(l[1])
		}
		rows = append(rows, row)
	}
	return rows
}

func (c *client) wantTasks(want ...string) {
	c.t.Helper()
	if got := c.tasks(); fmt.Sprint(got) != fmt.Sprint(want) {
		c.t.Fatalf("at %s\n got %q\nwant %q", c.at, got, want)
	}
}

func (c *client) undoAt() string {
	c.t.Helper()
	m := regexp.MustCompile(`name="at" value="(\d+)"`).FindStringSubmatch(c.body)
	if m == nil {
		c.t.Fatalf("no Undo on %s", c.at)
	}
	return m[1]
}

func TestTaskLifecycle(t *testing.T) {
	c := start(t)
	c.post("/tasks?list=1", "title", "  Buy \t <b>milk</b>  ", "due", "2026-12-23")
	c.wantAt("/?list=1")
	c.wantTasks("Buy <b>milk</b> | Tomorrow")
	c.hasNot("<b>milk")

	c.get("/?list=1&edit=1")
	c.has(`id="edit-title"`, `value="Buy &lt;b&gt;milk&lt;/b&gt;"`, `value="2026-12-23"`, `<option value="1" selected>`)

	c.post("/tasks/1?list=1", "title", "Buy oat milk", "due", "2026-12-24", "list_id", "3")
	c.wantAt("/?list=1")
	c.wantTasks()
	c.get("/?list=3")
	c.wantTasks("Buy oat milk | Thu")

	c.post("/tasks/1/done?list=3", "done", "1")
	c.wantAt("/?list=3")
	c.wantTasks()
	c.has("0 open · 1 done")
	c.get("/?list=3&show=done")
	c.wantTasks("Buy oat milk | Done today")

	// Checked again from an old page, it keeps the time it was first done.
	c.now = c.now.AddDate(0, 0, 1)
	c.post("/tasks/1/done?list=3&show=done", "done", "1")
	c.wantTasks("Buy oat milk | Done yesterday")

	c.post("/tasks/1/done?list=3&show=done", "done", "0")
	c.wantAt("/?list=3&show=done")
	c.wantTasks()
	c.get("/?list=3")
	c.wantTasks("Buy oat milk | Tomorrow")
}

func TestAddGoesWhereYouAre(t *testing.T) {
	c := start(t)
	c.get("/")
	c.has(`placeholder="Add a task to Personal"`)
	c.get("/?list=2")
	c.has(`placeholder="Add a task to Work"`)

	c.post("/tasks", "title", "From all")
	c.wantAt("/")
	c.get("/?list=1")
	c.wantTasks("From all")

	c.post("/tasks?list=2&show=done", "title", "From done")
	c.wantAt("/?list=2")
	c.wantTasks("From done")
	c.post("/tasks?list=2&show=all", "title", "From the All view")
	c.wantAt("/?list=2&show=all")

	c.post("/tasks", "title", strings.Repeat("a", 2001))
	c.wantStatus(400)
	c.post("/tasks", "title", strings.Repeat("a", 2000))
	c.wantStatus(200)
	c.post("/tasks", "title", strings.Repeat("a", 70_000))
	c.wantStatus(400)
}

func TestOrderAndLabels(t *testing.T) {
	c := start(t)
	for _, task := range [][2]string{
		{"Undated, older", ""}, {"Next year", "2027-01-05"}, {"Late", "2026-12-15"}, {"Today", "2026-12-22"},
		{"Later", "2026-12-29"}, {"Undated, newer", ""},
	} {
		c.post("/tasks", "title", task[0], "due", task[1])
	}
	open := []string{"Late | Overdue · Dec 15", "Today | Today", "Later | Dec 29", "Next year | Jan 5, 2027",
		"Undated, newer", "Undated, older"}
	c.wantTasks(open...)

	c.post("/tasks", "title", "Done first", "due", "2026-12-01")
	c.post("/tasks", "title", "Done last")
	c.post("/tasks/7/done", "done", "1")
	c.now = c.now.Add(time.Minute)
	c.post("/tasks/8/done", "done", "1")
	c.get("/?show=all")
	c.wantTasks(append(open, "Done last | Done today", "Done first | Done today")...)
}

func TestLists(t *testing.T) {
	c := start(t)
	c.get("/")
	names := regexp.MustCompile(`</i><span>(.*?)</span>`).FindAllStringSubmatch(c.body, -1)
	if got := fmt.Sprint(names); !regexp.MustCompile(`All tasks\].*Personal\].*Work\].*Home\]`).MatchString(got) || len(names) != 4 {
		t.Fatalf("lists are %s", got)
	}

	c.post("/lists?show=done", "name", " Garden  <plan> ")
	c.wantAt("/?list=4")
	c.has(`<h1 id="heading" tabindex="-1">Garden &lt;plan&gt;</h1>`, "Delete list")
	c.post("/lists/4?list=4", "name", "Yard")
	c.wantAt("/?list=4")
	c.has("Yard")
	c.hasNot("Garden")

	c.post("/tasks?list=4", "title", "Rake")
	c.hasNot("Delete list")
	c.post("/lists/4/delete?list=4")
	c.wantStatus(400)
	c.post("/tasks/1/done?list=4", "done", "1")
	c.post("/lists/4/delete?list=4") // done tasks count too
	c.wantStatus(400)

	c.post("/tasks/1/delete?list=4")
	at := c.undoAt()
	c.post("/lists/4/delete?list=4")
	c.wantAt("/")
	c.hasNot("Yard")

	// The task outlived its list, so it comes back in the first one, and a new list
	// doesn't take the old one's address.
	c.post("/lists", "name", "Shed")
	c.wantAt("/?list=5")
	c.post("/undo", "at", at)
	c.wantStatus(200)
	c.get("/?list=1&show=done")
	c.wantTasks("Rake | Done today")

	for _, id := range []string{"2", "3", "5"} {
		c.post("/lists/" + id + "/delete")
		c.wantStatus(200)
	}
	c.post("/tasks/1/delete")
	c.post("/lists/1/delete")
	c.wantStatus(400)
	c.has("The last list")
}

func TestUnknownList(t *testing.T) {
	c := start(t)
	for _, path := range []string{"/?list=9", "/?list=x", "/?list=0"} {
		c.get(path)
		c.wantStatus(404)
	}
	for _, path := range []string{"/lists/9", "/lists/x"} {
		c.post(path, "name", "Name")
		c.wantStatus(404)
		c.post(path + "/delete")
		c.wantStatus(404)
	}
	c.post("/tasks?list=9", "title", "Lost")
	c.wantStatus(404)
	for _, path := range []string{"/lists", "/lists/1"} {
		c.post(path, "name", " \t ")
		c.wantStatus(400)
	}
}

func TestDeleteAndUndo(t *testing.T) {
	c := start(t)
	c.post("/tasks?list=2", "title", "Call Sam", "due", "2026-12-22")
	c.post("/tasks/1/delete?list=2")
	c.has("Deleted “Call Sam”")
	c.wantTasks()
	at := c.undoAt()

	c.get("/?list=2") // the next action takes the notice away
	c.hasNot("Deleted")
	c.post("/tasks/1/delete?list=2") // it is already gone
	c.wantStatus(404)

	c.post("/undo?list=2", "at", at)
	c.wantAt("/?list=2")
	c.hasNot("Deleted")
	c.wantTasks("Call Sam | Today")
	c.post("/undo?list=2", "at", at)
	c.wantStatus(404)

	c.post("/tasks", "title", "Second")
	c.post("/tasks/1/done", "done", "1")
	c.post("/tasks/2/done", "done", "1")
	c.post("/tasks/clear?show=done")
	c.has("Deleted 2 tasks")
	c.post("/tasks/clear?show=done") // nothing left
	c.wantAt("/?show=done")
	c.hasNot("Deleted")
}

func TestUndoBringsBackAllCleared(t *testing.T) {
	c := start(t)
	for _, id := range []string{"1", "2", "3"} {
		c.post("/tasks", "title", "Task "+id)
	}
	c.post("/tasks/3/delete") // at the same moment by the clock, but a deletion of its own
	c.post("/tasks/1/done", "done", "1")
	c.post("/tasks/2/done", "done", "1")
	c.post("/tasks/clear?show=done")
	c.has("0 open · 0 done", `<progress value="0" max="1"`)
	c.post("/undo?show=done", "at", c.undoAt())
	c.wantTasks("Task 2 | Done today", "Task 1 | Done today")
	c.has("0 open · 2 done", `<progress value="2" max="2"`)
}

func TestClearDoneStaysInItsList(t *testing.T) {
	c := start(t)
	for _, id := range []string{"1", "2"} {
		c.post("/tasks?list="+id, "title", "Task "+id)
		c.post("/tasks/"+id+"/done", "done", "1")
	}
	c.post("/tasks?list=1", "title", "Still open")
	c.post("/tasks/clear?list=1&show=all")
	c.has("Deleted “Task 1”")
	c.wantTasks("Still open")
	c.get("/?show=done")
	c.wantTasks("Task 2 | Done today")
}

func TestDeletedGoAfterADay(t *testing.T) {
	c := start(t)
	c.post("/tasks", "title", "Older")
	c.post("/tasks", "title", "Newer")
	c.post("/tasks/1/delete")
	older := c.undoAt()
	c.now = c.now.Add(2 * time.Hour)
	c.post("/tasks/2/delete")
	newer := c.undoAt()

	c.now = c.now.Add(23 * time.Hour)
	c.restart()
	c.post("/undo", "at", older)
	c.wantStatus(404)
	c.post("/undo", "at", newer)
	c.wantTasks("Newer")
}

func TestLabels(t *testing.T) {
	today := day(tuesday)
	want := map[int][2]string{
		-30: {"Overdue · Nov 22", "Done Nov 22"},
		-7:  {"Overdue · Dec 15", "Done Dec 15"},
		-6:  {"Overdue · Wed", "Done Wed"},
		-2:  {"Overdue · Sun", "Done Sun"},
		-1:  {"Overdue · yesterday", "Done yesterday"},
		0:   {"Today", "Done today"},
		1:   {"Tomorrow", ""},
		2:   {"Thu", ""},
		6:   {"Mon", ""},
		7:   {"Dec 29", ""},
		14:  {"Jan 5, 2027", ""},
	}
	for n, w := range want {
		d := today.AddDate(0, 0, n)
		if got := dueLabel(d, today); got != w[0] {
			t.Errorf("due in %d days: %q, want %q", n, got, w[0])
		}
		if got := doneLabel(d, today); n <= 0 && got != w[1] {
			t.Errorf("done %d days ago: %q, want %q", -n, got, w[1])
		}
	}
	// The clocks change on March 14, 2027, a day of 23 hours, and on November 7, of 25.
	for _, d := range []time.Time{
		time.Date(2027, 3, 13, 23, 30, 0, 0, california), time.Date(2027, 3, 14, 0, 30, 0, 0, california),
		time.Date(2027, 11, 6, 23, 30, 0, 0, california), time.Date(2027, 11, 7, 0, 30, 0, 0, california),
	} {
		today := day(d)
		if got := dueLabel(today.AddDate(0, 0, 1), today); got != "Tomorrow" {
			t.Errorf("the day after %s: %q", d, got)
		}
		if got := daysFrom(today, today.AddDate(0, 0, 7)); got != 7 {
			t.Errorf("a week after %s: %d days", d, got)
		}
	}
}

func TestBrowserZone(t *testing.T) {
	c := start(t)
	c.post("/tasks", "title", "Pay rent", "due", "2026-12-23")
	at, _ := url.Parse(c.srv.URL)
	for _, z := range []struct{ zone, today, label string }{
		{"", "2026-12-22", "Tomorrow"},
		{"America/Los_Angeles", "2026-12-22", "Tomorrow"},
		{"Asia/Kolkata", "2026-12-23", "Today"},
		{"Not/AZone", "2026-12-22", "Tomorrow"},
		{"../etc/passwd", "2026-12-22", "Tomorrow"},
	} {
		c.http.Jar.SetCookies(at, []*http.Cookie{{Name: "tz", Value: z.zone}})
		c.get("/")
		c.wantTasks("Pay rent | " + z.label)
		c.has(`data-zone="`+z.zone+`"`, `data-today="`+z.today+`"`)
	}
}

func TestTheme(t *testing.T) {
	c := start(t)
	c.get("/")
	c.has(`data-theme="system"`, `content="light dark"`)
	c.post("/tasks?list=2", "title", "Paint")
	for _, theme := range []string{"dark", "light"} {
		c.post("/theme?list=2&show=all&edit=1", "theme", theme)
		c.wantAt("/?edit=1&list=2&show=all") // the edit stays open
		c.has(`data-theme="`+theme+`"`, `content="`+theme+`"`)
		c.get("/?list=9")
		c.wantStatus(404)
		c.has(`data-theme="` + theme + `"`)
	}
	for _, theme := range []string{"pink", "system", ""} {
		c.post("/theme", "theme", theme)
		c.wantStatus(400)
	}
	c.post("/theme?list=x", "theme", "dark")
	c.wantStatus(404)
}

func TestFlags(t *testing.T) {
	c, err := parse([]string{"-hosts", "a.example,b.example", "-db", "/data/errand.db"})
	if err != nil || c.db != "/data/errand.db" || c.addr != "127.0.0.1:8080" || fmt.Sprint(c.hosts) != "[a.example b.example]" {
		t.Errorf("got %+v, %v", c, err)
	}
	// The space would hide -db, and errand would start on an empty file.
	if c, err := parse([]string{"-hosts", "a.example,", "b.example", "-db", "/data/errand.db"}); err == nil {
		t.Errorf("a stray word gave %+v", c)
	}
	if store, err := OpenStore("", time.Now); err == nil {
		store.Close()
		t.Error("a database with no file name opened")
	}
}

func TestHosts(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "errand.db"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := NewApp(store, time.UTC, slog.New(slog.DiscardHandler), " Todo.Example.ts.net", "", ":8080").Handler()
	for host, want := range map[string]int{
		"localhost:8080": 200, "LOCALHOST": 200, "127.0.0.1:8080": 200, "[::1]:8080": 200, "[::1]": 200, "100.64.0.7": 200,
		"todo.example.ts.net": 200, "todo.example.ts.net.:443": 200,
		"evil.example": 421, "evil.example:8080": 421, "localhost.evil.example": 421, "127.0.0.1.evil.example": 421,
	} {
		for _, path := range []string{"/", "/healthz", "/static/app.js"} {
			r := httptest.NewRequest("GET", path, nil)
			r.Host = host
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Errorf("GET %s from %s: %d, want %d", path, host, w.Code, want)
			}
		}
	}
	// To the browser, a site that points its name here is the same site.
	r := httptest.NewRequest("POST", "/tasks", strings.NewReader("title=Planted"))
	r.Host = "evil.example"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://evil.example")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if tasks, err := store.Tasks(r.Context(), 0, "all"); w.Code != 421 || err != nil || len(tasks) != 0 {
		t.Errorf("POST from another name: %d, and the tasks are %v (%v)", w.Code, tasks, err)
	}
}

func TestBadRequests(t *testing.T) {
	c := start(t)
	c.post("/tasks", "title", "Real")
	for _, bad := range []struct {
		status int
		path   string
		fields []string
	}{
		{400, "/tasks", []string{"title", "  "}},
		{400, "/tasks", []string{"title", "A", "due", "2026-02-30"}},
		{400, "/tasks", []string{"title", "A", "due", "tomorrow"}},
		{400, "/tasks/1", []string{"title", "", "list_id", "1"}},
		{404, "/tasks/1", []string{"title", "A", "list_id", "9"}},
		{404, "/tasks/1", []string{"title", "A"}},
		{404, "/tasks/9", []string{"title", "A", "list_id", "1"}},
		{404, "/tasks/x", []string{"title", "A", "list_id", "1"}},
		{404, "/tasks/9/done", []string{"done", "1"}},
		{400, "/tasks/1/done", []string{"done", "maybe"}},
		{404, "/tasks/9/delete", nil},
		{404, "/undo", []string{"at", "0"}},
		{400, "/undo", []string{"at", "x"}},
	} {
		c.post(bad.path, bad.fields...)
		if c.status != bad.status {
			t.Errorf("POST %s %q: %d, want %d", bad.path, bad.fields, c.status, bad.status)
		}
	}
	for name, value := range map[string]string{"Origin": "https://elsewhere.example", "Sec-Fetch-Site": "cross-site"} {
		req, _ := http.NewRequest("POST", c.srv.URL+"/tasks/1/delete", nil)
		req.Header.Set(name, value)
		c.do(req)
		c.wantStatus(403)
	}
	c.get("/")
	c.wantTasks("Real")
}

func TestStatic(t *testing.T) {
	c := start(t)
	c.get("/healthz")
	c.wantStatus(200)
	c.get("/")
	files := regexp.MustCompile(`(?:href|src)="(/static/[^"]+)"`).FindAllStringSubmatch(c.body, -1)
	if len(files) != 4 {
		t.Fatalf("the page links to %q", files)
	}
	c.hasNot("http://", "https://")
	for _, f := range files {
		c.get(f[1])
		c.wantStatus(200)
		if c.body == "" {
			t.Errorf("%s is empty", f[1])
		}
	}
	for _, path := range []string{"/static/page.html", "/static/nothing.css", "/nowhere"} {
		c.get(path)
		c.wantStatus(404)
	}

	// With the database gone, the answer is 500, and the detail stays in the log.
	store, err := OpenStore(filepath.Join(t.TempDir(), "gone.db"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
	var log strings.Builder
	h := NewApp(store, time.UTC, slog.New(slog.NewTextHandler(&log, nil)), "example.com").Handler()
	for _, path := range []string{"/", "/healthz"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 500 || strings.Contains(w.Body.String(), "sql") || !strings.Contains(log.String(), "sql") {
			t.Errorf("GET %s: %d\n%s\nlog: %s", path, w.Code, w.Body, log.String())
		}
	}
}

func TestReopenKeepsData(t *testing.T) {
	c := start(t)
	c.post("/tasks?list=2", "title", "Still here", "due", "2026-12-22")
	c.post("/lists/1", "name", "Mine")
	c.restart()
	c.get("/?list=2")
	c.wantTasks("Still here | Today")
	c.has("Mine")

	// A file from a newer errand is left alone.
	c.stop()
	store, err := OpenStore(c.path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if store, err := OpenStore(c.path, time.Now); err == nil {
		store.Close()
		t.Error("a database from a newer version opened")
	}
}
