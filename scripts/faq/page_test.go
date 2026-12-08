package main

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestPageAsksTheLinksQuestion opens the page with ?q= in headless Chrome,
// against the real handler and a fake model, and reads the DOM after the
// answer: the link's question was asked once and answered. (A DOM dump
// does not show a textarea's value, so the boxes are judged by what the
// server answered.)
func TestPageAsksTheLinksQuestion(t *testing.T) {
	const pipeline = "ssql from employees.csv | ssql where -if dept eq Engineering | ssql count"
	srv := pageServer(t, "Count them with linkreply:\n```bash\n"+pipeline+"\n```\n")
	dom := dumpPage(t, srv.URL+"/?q="+url.QueryEscape("how many engineers & <who>?"))
	if !strings.Contains(dom, "linkreply") {
		t.Fatalf("the answer is not on the page:\n%s", dom)
	}
	if hint := srv.URL + "/api/ask?format=sh' &gt; answer.sh"; !strings.Contains(dom, hint) {
		t.Errorf("the terminal hint does not name this server (%s)", hint)
	}
	if n := strings.Count(dom, `<div class="q">how many engineers &amp; &lt;who&gt;?</div>`); n != 1 {
		t.Errorf("the question is shown %d times, want once", n)
	}
}

// TestPageSendsTheLinksColumns: &columns= reaches the server as the
// visitor's columns, so the answer is checked against them.
func TestPageSendsTheLinksColumns(t *testing.T) {
	const pipeline = "ssql from data.csv | ssql group-by customer -sum amount total | ssql to table"
	srv := pageServer(t, "Sum them with colsreply:\n```bash\n"+pipeline+"\n```\n")
	dom := dumpPage(t, srv.URL+"/?q="+url.QueryEscape("total amount per customer")+"&columns="+url.QueryEscape("order_id,customer,amount"))
	if !strings.Contains(dom, "colsreply") {
		t.Fatalf("the answer is not on the page:\n%s", dom)
	}
	if !strings.Contains(dom, `<span class="badge verified">checked against your columns`) {
		t.Errorf("the answer was not checked against the link's columns")
	}
}

// pageServer is the real handler over a fake model.
func pageServer(t *testing.T, replies ...string) *httptest.Server {
	s, _ := testServer(t, replies...)
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	return srv
}

// dumpPage opens a page in headless Chrome and returns its DOM once the
// page has settled, its fetches included.
func dumpPage(t *testing.T, target string) string {
	chrome := ""
	for _, c := range []string{"google-chrome", "chromium", "google-chrome-stable"} {
		if p, err := exec.LookPath(c); err == nil {
			chrome = p
			break
		}
	}
	if chrome == "" {
		t.Skip("no chrome/chromium")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, chrome, "--headless=new", "--disable-gpu", "--no-sandbox",
		"--user-data-dir="+t.TempDir(), "--virtual-time-budget=30000", "--dump-dom", target).Output()
	if err != nil {
		t.Fatalf("chrome: %v", err)
	}
	return string(out)
}

// TestPageFramesThePlayground: the CSP lets the page frame the playground,
// and only it; -playground moves both the frame and the CSP; a URL that is
// not http(s) is refused.
func TestPageFramesThePlayground(t *testing.T) {
	s, _ := testServer(t, "unused")
	csp := func() string {
		r := newRequest("GET", "/", nil)
		r.RemoteAddr = "127.0.0.1:5555"
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		return w.Header().Get("Content-Security-Policy")
	}
	if c := csp(); !strings.Contains(c, "frame-src https://rosscartlidge.github.io;") || !strings.Contains(c, "frame-ancestors 'none'") {
		t.Errorf("CSP: %s", c)
	}
	if !strings.Contains(string(s.page), "const embedURL = playgroundURL;") {
		t.Errorf("the page does not frame the public playground by default")
	}
	if err := s.setPlayground("http://localhost:8933/playground.html"); err != nil {
		t.Fatal(err)
	}
	if c := csp(); !strings.Contains(c, "frame-src http://localhost:8933;") {
		t.Errorf("CSP after -playground: %s", c)
	}
	if !strings.Contains(string(s.page), `const embedURL = "http://localhost:8933/playground.html";`) {
		t.Errorf("the page does not frame the -playground one")
	}
	for _, bad := range []string{"javascript:alert(1)", "file:///etc/passwd", "localhost:8933"} {
		s2, _ := testServer(t, "unused")
		if err := s2.setPlayground(bad); err == nil {
			t.Errorf("-playground %q accepted", bad)
		}
	}
}

// TestPageRunsLocalFilesInThePlayground (DFC172): a visitor's file from
// their computer puts its header and 20 rows in the columns box, which is
// all the server sees; a checked answer reading it offers "Run on your
// whole file here", which frames the playground and, once it says it is
// ready, posts the WHOLE file and the pipeline to it. The page itself is
// driven from a same-origin harness (the real page has frame-ancestors
// 'none', so the harness serves its bytes without the CSP); the playground
// is a fake one on another origin that reports what it was sent. The real
// playground's side of the handoff is scripts/playground-test.sh's
// message-* cases.
func TestPageRunsLocalFilesInThePlayground(t *testing.T) {
	const pipeline = "ssql from My_Sales.csv | ssql group-by region -sum amount total | ssql to table"
	s, _ := testServer(t, "Sum them with localreply:\n```bash\n"+pipeline+"\n```\n")
	var fakeURL string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, fakePlayground)
	}))
	t.Cleanup(fake.Close)
	// Another origin than the FAQ's 127.0.0.1, as the real one is.
	fakeURL = strings.Replace(fake.URL, "127.0.0.1", "localhost", 1) + "/playground.html"
	if err := s.setPlayground(fakeURL); err != nil {
		t.Fatal(err)
	}
	api := s.handler()
	mux := http.NewServeMux()
	mux.HandleFunc("/faq", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(s.page)
	})
	mux.HandleFunc("/harness", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, localFileHarness)
	})
	mux.Handle("/api/", api)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	dom := dumpPage(t, srv.URL+"/harness")
	res, _, _ := strings.Cut(dom[strings.Index(dom, `<pre id="results">`)+1:], "</pre>")
	if !strings.Contains(res, "DONE") {
		t.Fatalf("the harness did not finish:\n%s", res)
	}
	for _, ln := range strings.Split(res, "\n") {
		if strings.HasPrefix(ln, "FAIL") {
			t.Error(ln)
		}
	}
	if t.Failed() || testing.Verbose() {
		t.Log(res)
	}
}

// fakePlayground speaks the playground's side of the handoff and reports
// to the harness (its parent's parent) what it was sent.
const fakePlayground = `<!doctype html><body>fake playground<script>
addEventListener('message', e => {
  if (e.source !== parent || !e.data || e.data.ssql !== 'workspace') return;
  const files = {};
  for (const [n, b] of Object.entries(e.data.files)) {
    const text = typeof b === 'string' ? b : new TextDecoder().decode(b);
    files[n] = { kind: typeof b === 'string' ? 'text' : 'bytes', lines: text.trim().split('\n').length, last: text.trim().split('\n').pop() };
  }
  parent.parent.postMessage({ test: 'got', origin: e.origin, p: e.data.p, files }, '*');
  e.source.postMessage({ ssql: 'loaded', v: 1, files: Object.keys(files), bytes: 4242424 }, e.origin);
});
parent.postMessage({ ssql: 'ready', v: 1 }, '*');
</script></body>`

// localFileHarness frames the FAQ page, gives it a 300-row file as if
// picked, asks, presses "Run on your whole file here" and records what
// the box held, what the fake playground got, and what the page said.
const localFileHarness = `<!doctype html><body>
<iframe id="faq" src="/faq" style="width:1000px;height:1400px"></iframe>
<pre id="results">RUNNING</pre>
<script>
const out = [];
const rec = (name, ok, detail) => out.push((ok ? 'PASS ' : 'FAIL ') + name + (ok ? '' : ' :: ' + detail));
let got = null;
addEventListener('message', e => { if (e.data && e.data.test === 'got') got = e.data; });
const until = async (f, n = 300) => {
  for (let i = 0; i < n && !f(); i++) {
    try { await fetch('/harness?ping=' + i, { cache: 'no-store' }); } catch (e) {}
    await new Promise(r => setTimeout(r, 30));
  }
  return f();
};
async function run() {
  const fr = document.getElementById('faq');
  // The frame's first document is about:blank, already complete: wait for the page's own.
  await until(() => { try { return typeof fr.contentWindow.useLocalFiles === 'function'; } catch (e) { return false; } });
  const w = fr.contentWindow, d = w.document;
  let csv = 'region,amount\n';
  for (let i = 1; i <= 300; i++) csv += (i % 2 ? 'north' : 'south') + ',' + i + '\n';
  await w.useLocalFiles([new File([csv], 'My Sales.csv'), new File(['x'], 'notes.txt')]);
  const box = d.getElementById('hdr').value.split('\n');
  rec('box-holds-header-and-20-rows', box[0] === '--- My_Sales.csv' && box[1] === 'region,amount' && box.length === 22 && box[21] === 'south,20', JSON.stringify(box.slice(0, 3)) + ' … ' + box.length + ' lines, last ' + box[box.length - 1]);
  rec('local-note', d.getElementById('localnote').textContent.includes('My_Sales.csv') && d.getElementById('localnote').textContent.includes('stay on your computer'), d.getElementById('localnote').textContent);
  d.getElementById('q').value = 'total amount per region';
  await w.ask();
  const ans = d.querySelector('.answer');
  rec('answer-checked-on-rows', !!ans && ans.textContent.includes('localreply') && ans.textContent.includes('verified: it ran on your rows'), ans ? ans.textContent.slice(0, 300) : d.getElementById('status').textContent);
  const btn = ans && ans.querySelector('.runhere');
  rec('run-here-offered', !!btn && btn.textContent.includes('Run on your whole file here') && ans.textContent.includes('with the rows sent'), ans ? ans.innerHTML.slice(0, 400) : '');
  if (!btn) return;
  btn.click();
  await until(() => got);
  rec('playground-got-the-whole-file', !!got && got.files['My_Sales.csv'] && got.files['My_Sales.csv'].kind === 'bytes' &&
    got.files['My_Sales.csv'].lines === 301 && got.files['My_Sales.csv'].last === 'south,300', JSON.stringify(got));
  rec('playground-got-the-pipeline', !!got && got.p.includes('ssql from My_Sales.csv') && got.p.includes('group-by region'), JSON.stringify(got && got.p));
  rec('sent-by-the-faq-page', !!got && got.origin === location.origin, JSON.stringify(got && got.origin));
  const note = () => (ans.querySelector('.here p') || {}).textContent || '';
  await until(() => note().includes('Press Run'));
  rec('page-says-loaded', note().includes('My_Sales.csv (4.2 MB)') && note().includes('Press Run there'), note());
}
run().catch(e => rec('harness-exception', false, String(e && e.stack || e))).finally(() => {
  document.getElementById('results').textContent = 'DONE\n' + out.join('\n');
});
</script></body>`

// TestPageSharedSessionKeepsTheColumns: a #s= link carries the columns box
// each question was asked with, and opening it puts the latest back, so a
// follow-up is checked against the same columns (Ross, 2026-12-01: a shared
// session lost "your own data").
func TestPageSharedSessionKeepsTheColumns(t *testing.T) {
	const pipeline = "ssql from data.csv | ssql group-by customer -sum amount total | ssql to table"
	srv := pageServer(t, "Sum them with sharedreply:\n```bash\n"+pipeline+"\n```\n")
	doc := `{"v":1,"t":"2026-12-01","x":[{"q":"what columns?","r":{"status":"prose","reply":"earlier"},"h":"order_id,customer,amount"}]}`
	var z bytes.Buffer
	w, _ := flate.NewWriter(&z, flate.BestCompression)
	w.Write([]byte(doc))
	w.Close()
	link := srv.URL + "/?q=" + url.QueryEscape("total amount per customer") + "#s=" + base64.RawURLEncoding.EncodeToString(z.Bytes())
	dom := dumpPage(t, link)
	if !strings.Contains(dom, "sharedreply") {
		t.Fatalf("the follow-up was not answered:\n%s", dom)
	}
	if !strings.Contains(dom, "3 columns in use") {
		t.Errorf("the shared columns are not back in the box")
	}
	if !strings.Contains(dom, `<span class="badge verified">checked against your columns`) {
		t.Errorf("the follow-up was not checked against the shared columns")
	}
}

// TestPageFilesRecipeRuns: the page's terminal recipe for several files,
// copied off the page and run by bash in a folder holding them, sends both
// and saves a script checked on their rows (Ross, 2026-12-01: from a
// terminal he could send only one file).
func TestPageFilesRecipeRuns(t *testing.T) {
	for _, tool := range []string{"jq", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	const pipeline = "ssql from orders.csv | ssql join customers.csv -using customer_id | ssql group-by name -sum amount total | ssql to table"
	srv := pageServer(t, "Join them:\n```bash\n"+pipeline+"\n```\n")
	dom := dumpPage(t, srv.URL+"/")
	m := regexp.MustCompile(`(?s)<pre id="curlfiles">(.*?)</pre>`).FindStringSubmatch(dom)
	if m == nil || strings.TrimSpace(m[1]) == "" {
		t.Fatalf("the page shows no recipe for several files")
	}
	dir := t.TempDir()
	for _, f := range []string{"orders.csv", "customers.csv"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "cmd", "ssql-playground", "data", f))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, f), b, 0o644)
	}
	cmd := exec.Command("bash", "-c", "set -o pipefail\n"+html.UnescapeString(m[1]))
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the recipe failed: %v\n%s", err, out)
	}
	script, _ := os.ReadFile(filepath.Join(dir, "answer.sh"))
	if !strings.Contains(string(script), "checked by running it on the rows you sent") || !strings.Contains(string(script), pipeline) {
		t.Errorf("the saved script was not checked on both files:\n%s", script)
	}
}

// TestPageHeaderRecipesRun: the page's two hand-written "header" commands,
// copied off the page and run by bash, save scripts checked as the page
// says: against the columns, then on the rows.
func TestPageHeaderRecipesRun(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	const pipeline = "ssql from data.csv | ssql group-by customer -sum amount total | ssql to table"
	reply := "Sum them:\n```bash\n" + pipeline + "\n```\n"
	srv := pageServer(t, reply, reply)
	dom := dumpPage(t, srv.URL+"/")
	m := regexp.MustCompile(`(?s)<pre id="curlheader">(.*?)</pre>`).FindStringSubmatch(dom)
	if m == nil {
		t.Fatalf("the page shows no header commands")
	}
	cmds := strings.Split(strings.TrimSpace(html.UnescapeString(m[1])), "\n\n")
	if len(cmds) != 2 {
		t.Fatalf("want two header commands, got %d:\n%s", len(cmds), m[1])
	}
	for i, want := range []string{"checked against your columns", "checked by running it on the rows you sent"} {
		dir := t.TempDir()
		cmd := exec.Command("bash", "-c", cmds[i])
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("command %d failed: %v\n%s", i+1, err, out)
		}
		script, _ := os.ReadFile(filepath.Join(dir, "answer.sh"))
		if !strings.Contains(string(script), want) || !strings.Contains(string(script), pipeline) {
			t.Errorf("command %d: want %q in the script:\n%s", i+1, want, script)
		}
	}
}

// TestPageShowsTheOutput: an answer shows the first lines of its output and
// the playground as a button, with no click (Ross, 2026-12-02: "both are
// easy to miss"); a longer output offers the rest.
func TestPageShowsTheOutput(t *testing.T) {
	const pipeline = "ssql from employees.csv | ssql to table"
	srv := pageServer(t, "All of them:\n```bash\n"+pipeline+"\n```\n")
	dom := dumpPage(t, srv.URL+"/?q="+url.QueryEscape("show me every employee"))
	m := regexp.MustCompile(`(?s)<div class="out"><div class="label">Output on the sample data</div><pre>(.*?)</pre><button type="button" class="link more">Show all (\d+) lines</button>`).FindStringSubmatch(dom)
	if m == nil {
		t.Fatalf("no output preview with a show-all button:\n%s", dom)
	}
	if n := strings.Count(m[1], "\n") + 1; n != 8 {
		t.Errorf("the preview shows %d lines, want 8:\n%s", n, m[1])
	}
	if !strings.Contains(dom, `<a class="cta" href="https://rosscartlidge.github.io/ssql/playground.html#p=`) {
		t.Errorf("the playground link is not a button")
	}
}

// TestPageLinksTheQuestion: each answer carries a ?q= link that asks its
// question again (Ross, 2026-12-08), with the column names it was asked
// about, never the rows; opening that link asks it.
func TestPageLinksTheQuestion(t *testing.T) {
	const pipeline = "ssql from data.csv | ssql group-by customer -sum amount total | ssql to table"
	srv := pageServer(t, "Sum them with qlinkreply:\n```bash\n"+pipeline+"\n```\n")
	q := "total amount & <customer>?"
	dom := dumpPage(t, srv.URL+"/?q="+url.QueryEscape(q)+"&columns="+url.QueryEscape("order_id,customer,amount"))
	m := regexp.MustCompile(`<a class="qlink" href="([^"]+)">`).FindStringSubmatch(dom)
	if m == nil {
		t.Fatalf("no question link on the page:\n%s", dom)
	}
	link, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	if got := link.Query().Get("q"); got != q {
		t.Errorf("the link asks %q, want %q", got, q)
	}
	if got := link.Query().Get("columns"); got != "order_id,customer,amount" {
		t.Errorf("the link's columns: %q", got)
	}
	again := dumpPage(t, link.String())
	if !strings.Contains(again, "qlinkreply") || !strings.Contains(again, `<span class="badge verified">checked against your columns`) {
		t.Errorf("opening the link did not ask the question with its columns")
	}
}
