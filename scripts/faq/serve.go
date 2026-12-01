package main

import (
	"bytes"
	"compress/flate"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// The FAQ service (DFC169 phase 2). Ross, 2026-11-16: the local network and
// the tailnet only, no Tailscale Funnel yet. So the service answers only
// clients whose address is private (loopback, RFC 1918, Tailscale's ranges)
// and refuses anything Funnel forwarded, which arrives over loopback but
// carries Tailscale-Funnel-Request. Turning Funnel on would then fail
// loudly instead of quietly publishing a laptop: going public is a code
// change, made with the per-address rate limits a public service needs.

//go:embed page.html
var pageHTML []byte

const (
	maxQuestion = 2 << 10
	maxWaiting  = 4
	playground  = "https://rosscartlidge.github.io/ssql/playground.html"
)

type server struct {
	f       *faq
	llm     ollama
	run     chan struct{} // one question at a time: one GPU
	waiting atomic.Int32  // questions queued or running
	logPath string        // "" keeps nothing
	logMax  int64         // past this size the log moves to .1 (0: no cap)
	logPerm os.FileMode   // 0600, or 0640 with -log-shared
	logMu   sync.Mutex
	tmp     string       // where visitors' data.csv directories go
	page    []byte       // the page as this mode says it
	embed   string       // the playground the page frames to run a visitor's own files (DFC172)
	public  bool         // -public: Funnel's instance (public.go)
	limit   *limiter     // -public: questions per client and per day
	votes   ballots      // the answers that can be voted on
	lan     []*net.IPNet // -lan: the local networks privateOnly answers besides loopback and the tailnet
}

type askRequest struct {
	Question string    `json:"question"`
	Header   string    `json:"header,omitempty"`
	Previous *exchange `json:"previous,omitempty"` // the exchange a follow-up follows
}

// maxPrevReply caps the earlier reply a follow-up carries.
const maxPrevReply = 8 << 10

type askResponse struct {
	ID         string   `json:"id,omitempty"` // names the answer for a vote; only when the log is kept
	Reply      string   `json:"reply"`
	Pipeline   string   `json:"pipeline,omitempty"`
	Verified   bool     `json:"verified"`
	RanOn      string   `json:"ran_on,omitempty"`  // sample, your-columns, your-rows, setup, generated
	Program    string   `json:"program,omitempty"` // with ran_on generated: Go or Rust
	Output     string   `json:"output,omitempty"`
	Failure    string   `json:"failure,omitempty"`
	Status     string   `json:"status"` // verified, unverified, unsupported, illustration, setup, prose
	Playground string   `json:"playground,omitempty"`
	Docs       []string `json:"docs,omitempty"`
	Seconds    float64  `json:"seconds"`
}

// logLine is what is kept of a question: never the address, never the
// pasted data (only how much of it there was).
type logLine struct {
	Time        string  `json:"time"`
	ID          string  `json:"id,omitempty"` // what a vote line names
	Question    string  `json:"question"`
	PastedFiles int     `json:"pasted_files,omitempty"`
	PastedCols  int     `json:"pasted_cols,omitempty"`
	PastedRows  int     `json:"pasted_rows,omitempty"`
	FollowUp    bool    `json:"follow_up,omitempty"`
	Model       string  `json:"model"`
	Pipeline    string  `json:"pipeline,omitempty"`
	Status      string  `json:"status"`
	Failure     string  `json:"failure,omitempty"`
	Reply       string  `json:"reply,omitempty"`   // the model's answer, so prose can be reviewed (2026-11-21)
	Revised     bool    `json:"revised,omitempty"` // the review turn changed the pipeline
	Public      bool    `json:"public,omitempty"`  // asked of the public instance
	Corrections int     `json:"corrections"`
	Seconds     float64 `json:"seconds"`
	// What the question cost the model, over every call it took: the
	// first, each correction, the review (DFC169 §12.24). TokensIn counts
	// each call's whole prompt, as a hosted model bills it; Ollama reports
	// the cached part in it too.
	ModelCalls int `json:"model_calls,omitempty"`
	TokensIn   int `json:"tokens_in,omitempty"`
	TokensOut  int `json:"tokens_out,omitempty"`
	// The pipelines before the answer, oldest first, and why each was not
	// kept (DFC169 §12.32).
	Attempts []attempt `json:"attempts,omitempty"`
}

func newServer(f *faq, llm ollama, logPath string) *server {
	return &server{f: f, llm: llm, run: make(chan struct{}, 1), logPath: logPath, logMax: 64 << 20, logPerm: 0o600, tmp: os.TempDir(), page: pageHTML, embed: playground}
}

// makePublic turns s into the public instance: the public footer and the
// limits per client and per day.
func (s *server) makePublic(perHour, perDay int) error {
	page, err := publicPage(pageHTML)
	if err != nil {
		return err
	}
	s.page, s.public, s.limit = page, true, newLimiter(perHour, perDay)
	return nil
}

// embedLine is the page's line naming the playground it frames.
var embedLine = []byte("const embedURL = playgroundURL;")

// setPlayground makes the page frame another playground than the public
// one, to run a visitor's own files: a local build, to try the playground
// before it is deployed, or a test's. The CSP's frame-src follows it.
// Call it after makePublic, which starts from the embedded page again.
func (s *server) setPlayground(u string) error {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "https" && p.Scheme != "http") || p.Host == "" || p.User != nil {
		return fmt.Errorf("-playground %q: want an http(s) URL of playground.html", u)
	}
	if !bytes.Contains(s.page, embedLine) {
		return fmt.Errorf("page.html no longer says %q; update setPlayground", embedLine)
	}
	q, _ := json.Marshal(p.String()) // json escapes < > &, so it cannot end the script
	s.page = bytes.Replace(s.page, embedLine, []byte("const embedURL = "+string(q)+";"), 1)
	s.embed = p.String()
	return nil
}

// origin is a URL's scheme and host, as a CSP source.
func origin(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return "'none'"
	}
	return p.Scheme + "://" + p.Host
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(s.page)
	})
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		h := map[string]any{"model": s.llm.model, "busy": s.waiting.Load(), "logging": s.logPath != "", "public": s.public}
		if s.limit != nil {
			h["today"] = s.limit.today()
		}
		writeJSON(w, http.StatusOK, h)
	})
	mux.HandleFunc("POST /api/ask", s.ask)
	mux.HandleFunc("POST /api/vote", s.vote)
	if s.public {
		return publicOnly(s.embed, sameSite(mux))
	}
	return s.privateOnly(sameSite(mux))
}

// securityHeaders: the page's own script and style, and one frame, the
// playground that runs a visitor's own files (DFC172). The engine runs in
// the playground's origin, never this one, so no wasm-unsafe-eval here.
func securityHeaders(w http.ResponseWriter, embed string) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-src "+origin(embed)+"; frame-ancestors 'none'")
}

// privateOnly answers loopback, the tailnet and the -lan networks, and
// refuses everything else. Every private address was answered until
// 2026-11-25, so on a café's network its other guests could use the FAQ
// (DFC169 §12.16); the home network is now named (-lan 192.168.4.0/22).
func (s *server) privateOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Tailscale-Funnel-Request") != "" {
			http.Error(w, "this FAQ is not public yet", http.StatusForbidden)
			return
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		if err != nil || ip == nil || !allowedIP(ip, s.lan) {
			http.Error(w, "this FAQ answers its own network and the tailnet only", http.StatusForbidden)
			return
		}
		securityHeaders(w, s.embed)
		next.ServeHTTP(w, r)
	})
}

var tailnet4, tailnet6 = mustCIDR("100.64.0.0/10"), mustCIDR("fd7a:115c:a1e0::/48")

// allowedIP: loopback, the Tailscale ranges (the CGNAT block Tailscale
// assigns from, and its ULA prefix), and the -lan networks.
func allowedIP(ip net.IP, lan []*net.IPNet) bool {
	if ip.IsLoopback() || tailnet4.Contains(ip) || tailnet6.Contains(ip) {
		return true
	}
	for _, n := range lan {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// sameSite refuses what another web site can make a visitor's browser
// send (DFC169 §12.16). A Host naming a public domain is DNS rebinding:
// a page whose name resolved to this machine, reading its answers. A
// POST that is not JSON is a cross-site form or a no-preflight fetch;
// requiring application/json makes a browser ask first (CORS preflight),
// and nothing here says yes.
func sameSite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !trustedHost(r.Host) {
			http.Error(w, "unexpected Host", http.StatusMisdirectedRequest)
			return
		}
		if r.Method == http.MethodPost {
			if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "send JSON (Content-Type: application/json)")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// trustedHost: an IP address, localhost, a single-label name (the
// machine's own, or a MagicDNS short name), or a name under a suffix no
// stranger's DNS can answer for this machine: the tailnet's .ts.net and
// the local suffixes.
func trustedHost(hostport string) bool {
	h := hostport
	if hh, _, err := net.SplitHostPort(hostport); err == nil {
		h = hh
	}
	h = strings.TrimSuffix(strings.ToLower(strings.Trim(h, "[]")), ".")
	switch {
	case h == "":
		return false
	case net.ParseIP(h) != nil, h == "localhost", !strings.Contains(h, "."):
		return true
	}
	for _, sfx := range []string{".ts.net", ".local", ".lan", ".home.arpa", ".internal"} {
		if strings.HasSuffix(h, sfx) {
			return true
		}
	}
	return false
}

// cidrList is a repeatable -lan flag.
type cidrList []*net.IPNet

func (c *cidrList) String() string {
	var ss []string
	for _, n := range *c {
		ss = append(ss, n.String())
	}
	return strings.Join(ss, " ")
}

func (c *cidrList) Set(v string) error {
	_, n, err := net.ParseCIDR(v)
	if err != nil {
		return fmt.Errorf("-lan takes a network such as 192.168.4.0/22: %v", err)
	}
	*c = append(*c, n)
	return nil
}

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

func (s *server) ask(w http.ResponseWriter, r *http.Request) {
	// ?format=sh answers a terminal: the checked pipeline as a script, in
	// plain text (scriptOf), and every refusal in plain text too.
	writeError := writeError
	switch r.URL.Query().Get("format") {
	case "":
	case "sh":
		writeError = writeScriptError
	default:
		writeError(w, http.StatusBadRequest, "format: sh, or leave it out for JSON")
		return
	}
	var req askRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxQuestion+maxPaste+maxPrevReply+4096)).Decode(&req); err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "the question or the pasted data is too long, or not JSON")
		return
	}
	req.Question = strings.TrimSpace(req.Question)
	switch {
	case req.Question == "":
		writeError(w, http.StatusBadRequest, "ask a question")
		return
	case len(req.Question) > maxQuestion:
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the question is over %d KB", maxQuestion>>10))
		return
	case strings.ContainsFunc(req.Question, controlChar):
		// A question is kept in the log and read in a terminal: an escape
		// sequence in it would reach that terminal (DFC169 §12.16).
		writeError(w, http.StatusBadRequest, "the question holds a control character; type it as plain text")
		return
	}
	if p := req.Previous; p != nil {
		p.Question, p.Reply = strings.TrimSpace(p.Question), strings.TrimSpace(p.Reply)
		if p.Question == "" || p.Reply == "" || len(p.Question) > maxQuestion || len(p.Reply) > maxPrevReply {
			req.Previous = nil // an unusable earlier exchange: answer the question alone
		}
	}
	var v *visitor
	if strings.TrimSpace(req.Header) != "" {
		var err error
		if v, err = newVisitor(s.tmp, s.f.box.dataDir, req.Header); err != nil {
			writeError(w, http.StatusBadRequest, "your columns: "+err.Error())
			return
		}
		defer os.RemoveAll(v.dir)
	}
	if s.waiting.Add(1) > maxWaiting+1 {
		s.waiting.Add(-1)
		writeError(w, http.StatusServiceUnavailable, "busy answering other questions; try again in a minute")
		return
	}
	defer s.waiting.Add(-1)
	// Counted only once the question is accepted: a malformed or turned
	// away one costs the visitor nothing.
	if s.limit != nil {
		if msg, retry := s.limit.allow(clientKey(r)); msg != "" {
			w.Header().Set("Retry-After", fmt.Sprint(int(retry.Seconds())+1))
			writeError(w, http.StatusTooManyRequests, msg)
			return
		}
	}
	select {
	case s.run <- struct{}{}:
	case <-r.Context().Done():
		return
	}
	start := time.Now()
	a := s.f.askAfter(s.llm, req.Question, v, req.Previous)
	<-s.run
	resp := respond(a, v, time.Since(start))
	if s.logPath != "" {
		resp.ID = s.votes.issue(req.Question)
	}
	s.record(req, v, a, resp)
	if r.URL.Query().Get("format") == "sh" {
		code, body := scriptOf(req.Question, resp, start)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(code)
		io.WriteString(w, body)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// scriptOf is an answer as a terminal wants it (?format=sh): a checked
// pipeline is a script to save, read and run, with the question and how it
// was checked as comments. Anything else is 422 and a refusal script, the
// reply as comments, which says why and exits 1 when run.
func scriptOf(question string, resp askResponse, when time.Time) (int, string) {
	if !resp.Verified || resp.Pipeline == "" {
		var detail []string
		if resp.Failure != "" {
			detail = append(detail, resp.Failure)
		}
		msg := "no checked pipeline for this question (" + resp.Status + ")"
		if resp.Reply != "" {
			detail = append(detail, "", resp.Reply)
			msg += "; its reply is in this file"
		}
		return http.StatusUnprocessableEntity, refusalScript(msg, detail...)
	}
	var b strings.Builder
	b.WriteString("#!/bin/bash\n")
	comment := func(text string) { writeComment(&b, text) }
	comment(question)
	comment("ssql FAQ, " + when.Format("2006-01-02") + ": " + checkedHow(resp.RanOn) + ".")
	comment("It comes from a model: read it before you run it.")
	b.WriteString(strings.TrimSpace(resp.Pipeline) + "\n")
	return http.StatusOK, b.String()
}

// checkedHow says what a verified answer's ran_on means.
func checkedHow(ranOn string) string {
	switch ranOn {
	case "your-columns":
		return "checked against your columns, not run"
	case "your-rows":
		return "checked by running it on the rows you sent"
	case "generated":
		return "checked by building and running the program it generates"
	case "setup":
		return "checked by running it with its setup lines"
	default:
		return "checked by running it on the playground's sample data"
	}
}

// writeComment writes text as shell comment lines.
func writeComment(b *strings.Builder, text string) {
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		b.WriteString(strings.TrimRight("# "+line, " ") + "\n")
	}
}

// refusalScript is what a terminal gets instead of a pipeline: a script
// that says why on stderr and exits 1, with any detail (ssql's failure, the
// model's reply) as comments. The HTTP code still says it is a refusal,
// so `curl --fail-with-body` saves it and exits 22 (Ross, 2026-12-01: over
// the quota, `curl -sf` left an empty answer.sh that ran and said nothing).
func refusalScript(msg string, detail ...string) string {
	var b strings.Builder
	b.WriteString("#!/bin/bash\n")
	writeComment(&b, "ssql FAQ: "+msg)
	for _, d := range detail {
		writeComment(&b, d)
	}
	b.WriteString("echo " + shellQuote("ssql FAQ: "+msg) + " >&2\nexit 1\n")
	return b.String()
}

// writeScriptError is writeError for ?format=sh: a refusal script.
func writeScriptError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	io.WriteString(w, refusalScript(msg))
}

// controlChar is a control character other than tab, newline and
// carriage return, which typing a question can produce.
func controlChar(r rune) bool {
	return unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r'
}

// respond is what the page shows of an answer.
func respond(a answer, v *visitor, took time.Duration) askResponse {
	resp := askResponse{Reply: a.Reply, Pipeline: a.Pipeline, RanOn: a.RanOn, Program: a.Program, Docs: a.Docs, Seconds: took.Seconds()}
	switch {
	case a.Reply == "" && a.Failure != "":
		resp.Status, resp.Failure = "error", "the model did not answer: "+a.Failure
	case a.Unsupported:
		resp.Status = "unsupported"
	case a.Pipeline == "":
		resp.Status = "prose"
	case a.Illustrative:
		resp.Status = "illustration"
	case a.Setup && a.Ran:
		resp.Status, resp.Verified = "verified", true
	case a.Setup && a.Failure == "":
		resp.Status = "setup" // install lines only: nothing here can run them
	case a.RanOn == "generated":
		resp.Status, resp.Verified, resp.Output = "verified", true, clip(a.Output, 32<<10) // the program is the answer
	case a.Ran || a.Checked:
		resp.Status, resp.Verified, resp.Output = "verified", true, clip(a.Output, 4000)
	default:
		resp.Status, resp.Failure = "unverified", a.Failure
	}
	// The playground holds the same sample files (TestSamplesAreThePlaygrounds),
	// and a visitor's files the pipeline reads travel in the link itself.
	if resp.Verified && !a.Setup && a.RanOn != "generated" && !echoesDocument(a.Pipeline) {
		resp.Playground = playgroundLink(runnable(a.Pipeline), v)
	}
	return resp
}

// playgroundLink opens a pipeline in the playground: #p= with the
// pipeline alone, or #w= (a workspace) with the visitor's files it reads,
// as raw deflate of {v:1, p, f:{name: contents}}, the playground's
// workspaceFromHash. The data goes only into the link: the playground
// is a static page and a fragment never reaches its server, and the
// question log never keeps the link.
func playgroundLink(pipeline string, v *visitor) string {
	var files []visitorFile
	if v != nil {
		files = v.read(pipeline)
	}
	if len(files) == 0 {
		return playground + "#p=" + base64.RawURLEncoding.EncodeToString([]byte(pipeline))
	}
	ws := struct {
		V int               `json:"v"`
		P string            `json:"p"`
		F map[string]string `json:"f"`
	}{V: 1, P: pipeline, F: map[string]string{}}
	for _, f := range files {
		ws.F[f.name] = string(f.csv)
	}
	doc, _ := json.Marshal(ws)
	var buf bytes.Buffer
	zw, _ := flate.NewWriter(&buf, flate.BestCompression)
	zw.Write(doc)
	zw.Close()
	return playground + "#w=" + base64.RawURLEncoding.EncodeToString(buf.Bytes())
}

func (s *server) record(req askRequest, v *visitor, a answer, resp askResponse) {
	if s.logPath == "" {
		return
	}
	l := logLine{Time: time.Now().UTC().Format(time.RFC3339), ID: resp.ID, Question: req.Question, Model: s.llm.model,
		Pipeline: a.Pipeline, Status: resp.Status, Failure: firstLine(resp.Failure), Reply: clip(a.Reply, 8<<10), Revised: a.Revised, Corrections: a.Retries, Seconds: resp.Seconds,
		ModelCalls: a.Calls, TokensIn: a.PromptTokens, TokensOut: a.GenTokens, Attempts: a.Attempts}
	if v != nil {
		l.PastedFiles, l.PastedCols, l.PastedRows = v.counts()
		l.Failure = v.redact(l.Failure, a.Pipeline)
		l.Attempts = slices.Clone(l.Attempts)
		for i, at := range l.Attempts {
			l.Attempts[i].Failure = v.redact(at.Failure, at.Pipeline)
		}
	}
	l.FollowUp, l.Public = req.Previous != nil, s.public
	s.appendLog(l)
}

// appendLog adds one JSON line to the question log.
func (s *server) appendLog(line any) {
	b, _ := json.Marshal(line)
	s.logMu.Lock()
	defer s.logMu.Unlock()
	// One old generation is kept, so the log cannot fill the disk.
	if fi, err := os.Stat(s.logPath); err == nil && s.logMax > 0 && fi.Size() >= s.logMax {
		if err := os.Rename(s.logPath, s.logPath+".1"); err != nil {
			fmt.Fprintln(os.Stderr, "faq: question log:", err)
		}
	}
	f, err := os.OpenFile(s.logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, s.logPerm)
	if err != nil {
		fmt.Fprintln(os.Stderr, "faq: question log:", err)
		return
	}
	defer f.Close()
	// Chmod, not the create mode, so the service's umask (the public
	// unit's is 0077) cannot take the group's read away.
	if err := f.Chmod(s.logPerm); err != nil {
		fmt.Fprintln(os.Stderr, "faq: question log:", err)
	}
	f.Write(append(b, '\n'))
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// listenAddr resolves `tailscale:PORT` to this machine's Tailscale address,
// as `ssql serve -listen-http` does.
func listenAddr(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "tailscale" {
		return addr, err
	}
	ifs, err := net.InterfaceAddrs()
	if err != nil {
		return "", err
	}
	for _, a := range ifs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && tailnet4.Contains(n.IP) {
			return net.JoinHostPort(n.IP.String(), port), nil
		}
	}
	return "", fmt.Errorf("-listen %s: no Tailscale address on any interface (is tailscale up?)", addr)
}

// shareLog makes the log's directory, and sets the directory's and any
// existing log's permissions: the group may read them with -log-shared,
// no one but the owner without it. Chmod, so the umask has no say.
func shareLog(path string, shared bool) error {
	dirPerm, filePerm := os.FileMode(0o700), os.FileMode(0o600)
	if shared {
		dirPerm, filePerm = 0o750, 0o640
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	if err := os.Chmod(dir, dirPerm); err != nil {
		return err
	}
	for _, f := range []string{path, path + ".1"} {
		if err := os.Chmod(f, filePerm); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// defaultLog is where questions are kept.
func defaultLog() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "ssql-faq", "questions.jsonl")
}
