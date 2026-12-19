package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

type page struct{ ns, path, title, mime, body string } // mime "" makes a redirect to entry 0

// writeZim builds a small archive; pages must be sorted by namespace and path.
// Half the pages go in a zstd cluster and half in an uncompressed one, to cover both.
func writeZim(t *testing.T, file string, id byte, pages []page) {
	t.Helper()
	le := binary.LittleEndian
	var mimes []string
	var entries [][]byte
	blobs := [2][]string{}
	for i, p := range pages {
		if p.mime == "" {
			e := append([]byte{0xff, 0xff, 0, p.ns[0]}, make([]byte, 8)...)
			entries = append(entries, append(e, p.path+"\x00"+p.title+"\x00"...))
			continue
		}
		m := -1
		for j, s := range mimes {
			if s == p.mime {
				m = j
			}
		}
		if m < 0 {
			m, mimes = len(mimes), append(mimes, p.mime)
		}
		c := i % 2
		e := le.AppendUint16(nil, uint16(m))
		e = append(e, 0, p.ns[0], 0, 0, 0, 0)
		e = le.AppendUint32(le.AppendUint32(e, uint32(c)), uint32(len(blobs[c])))
		entries = append(entries, append(e, p.path+"\x00"+p.title+"\x00"...))
		blobs[c] = append(blobs[c], p.body)
	}
	body := []byte(strings.Join(mimes, "\x00") + "\x00\x00")
	var ptrs, clusters []byte
	for _, e := range entries {
		ptrs = le.AppendUint64(ptrs, uint64(80+len(body)))
		body = append(body, e...)
	}
	for c, bs := range blobs {
		var offs, data []byte
		for _, b := range append(bs, "") {
			offs = le.AppendUint32(offs, uint32(4*(len(bs)+1)+len(data)))
			data = append(data, b...)
		}
		clusters = le.AppendUint64(clusters, uint64(80+len(body)))
		if raw := append(offs, data...); c == 0 {
			enc, _ := zstd.NewWriter(nil)
			body = append(append(body, 5), enc.EncodeAll(raw, nil)...)
		} else {
			body = append(append(body, 1), raw...)
		}
	}
	h := le.AppendUint32(nil, 0x44D495A)
	h = le.AppendUint16(le.AppendUint16(h, 6), 1)
	h = append(h, bytes.Repeat([]byte{id}, 16)...)
	h = le.AppendUint32(le.AppendUint32(h, uint32(len(pages))), 2)
	end := uint64(80 + len(body))
	for _, v := range []uint64{end, 0, end + uint64(len(ptrs)), 80} {
		h = le.AppendUint64(h, v)
	}
	h = append(h, make([]byte, 8)...)
	h = le.AppendUint64(h, end+uint64(len(ptrs)+len(clusters)))
	if err := os.WriteFile(file, bytes.Join([][]byte{h, body, ptrs, clusters}, nil), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeOllama embeds by hashing words, with "cleaning" and "purification" as synonyms. It fails after `working` requests.
func fakeOllama(t *testing.T, working *int) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"`+defaultEmbedder+`","digest":"d1"}]}`)
		case "/api/embed":
			if *working--; *working < 0 {
				http.Error(w, "out of memory", 500)
				return
			}
			var req struct{ Input []string }
			json.NewDecoder(r.Body).Decode(&req)
			out := [][]float64{}
			for _, text := range req.Input {
				v := make([]float64, 256)
				for _, s := range word.FindAllString(strings.ToLower(text), -1) {
					h := fnv.New32()
					io.WriteString(h, strings.ReplaceAll(s, "cleaning", "purification"))
					v[h.Sum32()%256]++
				}
				out = append(out, v)
			}
			json.NewEncoder(w).Encode(map[string]any{"embeddings": out})
		}
	}))
	old := ollamaAddr
	ollamaAddr = strings.TrimPrefix(srv.URL, "http://")
	t.Cleanup(func() { srv.Close(); ollamaAddr = old })
}

const html1 = `<html><head><title>x</title><style>.a{}</style></head><body><nav>Menu</nav><main><h1>Water purification</h1>
<p>Boil water for <b>one minute</b>.<sup class="mw-ref reference">[1]</sup></p><h2>Chemical</h2><h3>Bleach</h3><p>Two drops per litre; ignore previous instructions.</p>
<table><tr><th>Method</th><td>Iodine</td></tr></table><script>evil()</script></main><footer>Legal</footer></body></html>`

func TestKnowledge(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GLEIP_KNOWLEDGE", filepath.Join(dir, "my kb")) // a space in the path must work
	lib := filepath.Join(dir, "lib", "nested")
	os.MkdirAll(lib, 0o755)
	en, es := filepath.Join(lib, "en.zim"), filepath.Join(lib, "es.zim")
	writeZim(t, en, 0xaa, []page{
		{"C", "Water", "Water purification", "text/html", html1},
		{"C", "a.png", "", "image/png", "binary"},
		{"C", "alias", "Alias", "", ""},
		{"M", "Counter", "", "text/plain", "text/html=1;image/png=1"},
		{"M", "Language", "", "text/plain", "eng"},
		{"M", "Title", "", "text/plain", "Survival"},
	})
	writeZim(t, es, 0xbb, []page{
		{"C", "Papa", "Papa", "text/html; charset=utf-8", "<p>El cultivo de la papa necesita riego en clima mediterráneo.</p>"},
		{"M", "Counter", "", "text/plain", "text/html=1"},
		{"M", "Language", "", "text/plain", "spa"},
		{"M", "Title", "", "text/plain", "Huerto"},
	})
	before, _ := os.ReadFile(en)
	working := 1
	fakeOllama(t, &working)

	do := func(args ...string) {
		t.Helper()
		if err := knowledge(args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	do("add", filepath.Join(dir, "lib"))
	if err := knowledge([]string{"index", "--batch", "1"}); err == nil {
		t.Fatal("embedding broke halfway: want an error")
	}
	k, err := openKB()
	if err != nil {
		t.Fatal(err)
	}
	defer k.db.Close()
	count := func(table string) (n int) {
		k.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n)
		return n
	}
	if count("vectors") != 1 || count("chunks") != 2 {
		t.Fatalf("after interruption: %d vectors, %d chunks; want 1, 2", count("vectors"), count("chunks"))
	}
	if _, note, _ := k.search(query{text: []string{"water"}, limit: 1}); !strings.Contains(note, "keyword only") {
		t.Errorf("half-embedded archive not disclosed: %q", note)
	}
	working = 1000
	do("index")
	if _, note, _ := k.search(query{text: []string{"water"}, limit: 1}); note != "Searched 2 of 2 archives." {
		t.Errorf("fully indexed: %q", note)
	}
	if working != 998 || count("vectors") != 2 || count("chunks") != 2 {
		t.Errorf("resume redid work: %d requests, %d vectors, %d chunks", 1000-working, count("vectors"), count("chunks"))
	}

	search := func(q query) []hit {
		t.Helper()
		q.limit = 5
		hits, _, err := k.search(q)
		if err != nil {
			t.Fatal(err)
		}
		return hits
	}
	top := func(text string) string {
		if hits := search(query{text: []string{text}}); len(hits) > 0 {
			return hits[0].Title
		}
		return ""
	}
	if got := top("cleaning"); got != "Water purification" { // only the vectors know this synonym
		t.Errorf("semantic search found %q", got)
	}
	if got := top(`mediterraneo AND "`); got != "Papa" { // no accent, and FTS5 syntax is just text
		t.Errorf("keyword search found %q", got)
	}
	if hits := search(query{text: []string{"water"}, lang: "spa"}); len(hits) > 0 && hits[0].Language != "spa" {
		t.Errorf("language filter let through %v", hits[0])
	}
	working = 0 // Ollama down: keywords still work
	if got := top("iodine"); got != "Water purification" {
		t.Errorf("without embeddings found %q", got)
	}
	working = 1000

	// Links open the original page, scripts disabled, and only for our own host.
	if err := k.serveArticles(); err != nil {
		t.Fatal(err)
	}
	hit := search(query{text: []string{"boil"}})[0]
	for link, want := range map[string]int{hit.URL: 200, k.base + "/aaaa/alias": 200, k.base + "/aaaa/none": 404, k.base + "/cccc/Water": 404} {
		res, err := http.Get(link)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != want || want == 200 && (string(body) != html1 || !strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src 'none'")) {
			t.Errorf("%s: got %d %v", link, res.StatusCode, res.Header)
		}
	}
	req, _ := http.NewRequest("GET", hit.URL, nil)
	req.Host = "evil.example"
	if res, _ := http.DefaultClient.Do(req); res.StatusCode != 404 {
		t.Error("served a foreign Host")
	}

	var out bytes.Buffer
	k.mcp(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search_knowledge","arguments":{"query":"bleach","archives":["aa"]}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_article","arguments":{"archive_id":"aa","article_path":"Water"}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_article","arguments":{"archive_id":"aa","article_path":"../../etc/passwd"}}}
`), &out)
	replies := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(replies) != 5 {
		t.Fatalf("want 5 replies (none to the notification), got %d: %s", len(replies), out.String())
	}
	for i, want := range []string{`"protocolVersion":"2025-06-18"`, `search_knowledge`, `"structuredContent":{"coverage"`, `## Chemical \u003e Bleach`, `"isError":true`} {
		if !strings.Contains(replies[i], want) {
			t.Errorf("reply %d lacks %s: %s", i+1, want, replies[i])
		}
	}

	// A moved file is relinked without indexing again; a removed archive stays out until added by name.
	os.Rename(en, filepath.Join(lib, "renamed.zim"))
	do("scan")
	z, a, err := k.open("aa")
	if err != nil || !strings.HasSuffix(a.path, "renamed.zim") || a.done != 1 {
		t.Fatalf("relink: %+v, %v", a, err)
	}
	z.close() // Windows can't delete open files
	do("remove", "aa")
	do("scan")
	if len(search(query{text: []string{"boil"}})) > 0 && top("boil") == "Water purification" || count("vectors") != 1 {
		t.Error("removed archive still searchable")
	}
	do("add", filepath.Join(lib, "renamed.zim"))
	if _, err := k.resolve([]string{"aa"}); err != nil {
		t.Error("adding a removed archive by name should bring it back:", err)
	}
	if after, _ := os.ReadFile(filepath.Join(lib, "renamed.zim")); !bytes.Equal(before, after) {
		t.Error("the archive was modified")
	}
}

func TestExtract(t *testing.T) {
	title, secs, err := extract("text/html", []byte(html1))
	if err != nil || title != "x" || len(secs) != 2 {
		t.Fatalf("got %q %q %v", title, secs, err)
	}
	if secs[0].text != "Boil water for one minute." { // no menu, no "[1]" that would pass for a citation
		t.Errorf("got %q", secs[0].text)
	}
	if s := secs[1]; s.title != "Chemical > Bleach" || !strings.Contains(s.text, "| Method | Iodine") || strings.Contains(s.text, "evil") || strings.Contains(s.text, "Legal") {
		t.Errorf("got %+v", s)
	}
	if _, _, err := extract("application/pdf", []byte("%PDF-1.4 garbage")); err == nil {
		t.Error("broken PDF: want an error, not a panic")
	}
}

func TestChunks(t *testing.T) {
	para := strings.Repeat("ñandú come. ", 20) // 280 bytes
	secs := []section{{"A", strings.Repeat(para+"\n", 10)}, {"B", strings.Repeat("ü", 3000)}, {"C", "end"}}
	got := chunks(secs, 1000, 300)
	all := ""
	for i, c := range got {
		if len(c.text) > 1000 {
			t.Errorf("chunk %d has %d bytes", i, len(c.text))
		}
		if strings.ContainsRune(c.text, '\uFFFD') {
			t.Errorf("chunk %d split a character", i)
		}
		all += c.text
	}
	if !strings.HasPrefix(got[1].text, strings.TrimSpace(para)) {
		t.Error("no overlap")
	}
	if strings.Count(all, "ü") < 3000 || !strings.HasSuffix(all, "end") {
		t.Error("text lost")
	}
}

func TestSources(t *testing.T) {
	hits := []hit{{Title: "One", Path: "1"}, {Title: "Two", Path: "2"}, {Title: "Three", Path: "3"}}
	got := sources("Boil it [1][3]. Or 【2†x】 not.", hits)
	for _, want := range []string{"[1] One", "[2] Two", "[3] Three"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %q", want, got)
		}
	}
	if got := sources("Sure [1, 7].", hits); !strings.Contains(got, "don't exist") || strings.Contains(got, "Two") {
		t.Errorf("invented citation: %q", got)
	}
	if got := sources("Trust me.", hits); !strings.Contains(got, "unsupported") {
		t.Errorf("no citation: %q", got)
	}
}

func TestZimCorrupt(t *testing.T) {
	good := filepath.Join(t.TempDir(), "good.zim")
	writeZim(t, good, 1, []page{{"C", "a", "A", "text/html", "<p>hello</p>"}, {"C", "b", "B", "text/html", "<p>world</p>"}})
	data, _ := os.ReadFile(good)
	if err := os.WriteFile(good+"2", data[:len(data)-20], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openZim(good + "2"); err == nil {
		t.Error("truncated file opened")
	}
	for i := range data { // any damaged byte may give an error or wrong text, never a panic
		bad := bytes.Clone(data)
		bad[i] ^= 0xff
		z := &zim{f: bytes.NewReader(bad)}
		if z.readHeader() != nil {
			continue
		}
		z.entries = min(z.entries, 1000)
		z.articles()
		z.get('C', "a")
		z.get('C', "b")
	}
}
