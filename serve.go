// Serves the knowledge library over HTTP: original articles for source links, and with `gleip knowledge serve`
// a chat page for phones and other computers plus the MCP tools for coding agents elsewhere.
package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

//go:embed page.html
var pageHTML []byte

// secret is part of every article link. Archive pages load their images by relative path and can't send a key,
// so the link itself is the permission. It changes with every start.
var secret = rand.Text()

// serveArticles serves articles on a random local port for as long as the process runs, and returns the link base.
func (k *kb) serveArticles() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /a/{secret}/{archive}/{path...}", k.article)
	go http.Serve(ln, mux)
	return "http://" + ln.Addr().String() + "/a/" + secret, nil
}

func (k *kb) article(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("secret") != secret {
		http.NotFound(w, r)
		return
	}
	z, _, err := k.open(r.PathValue("archive"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer z.close()
	e, data, err := z.get(z.content, r.PathValue("path"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Archive pages are untrusted: no scripts, and nothing loaded from or sent to the internet.
	if e.mime != "application/pdf" { // browsers refuse to show a sandboxed PDF
		w.Header().Set("Content-Security-Policy", "sandbox allow-popups; default-src "+r.Host+" data: 'unsafe-inline'; script-src 'none'; form-action 'none'")
	}
	w.Header().Set("Referrer-Policy", "no-referrer") // links out of an article mustn't carry the secret
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", e.mime)
	w.Write(data)
}

func (k *kb) serve(listen, model string, temperature float64, q query) error {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("can't listen on %s (port taken? choose another with --listen): %w", listen, err)
	}
	defer ln.Close()
	if err := ensureOllama(); err != nil {
		return err
	}
	keys := ""
	if !ln.Addr().(*net.TCPAddr).IP.IsLoopback() {
		if keys, err = ensureKeys("knowledge-keys"); err != nil {
			return err
		}
		fmt.Println("Open to your network; visitors need a key from", keys, "(one per line; changes apply immediately).")
		fmt.Println("This is plain HTTP: fine at home. Over the internet, put it behind HTTPS or a VPN, or keys travel in clear text.")
	}
	fmt.Printf("Serving your library, answers by %s. Ctrl-C stops it. Open:\n", model)
	if addr := ln.Addr().(*net.TCPAddr); addr.IP.IsUnspecified() {
		addrs, _ := net.InterfaceAddrs()
		for _, a := range addrs {
			if ip, ok := a.(*net.IPNet); ok && ip.IP.To4() != nil && !ip.IP.IsLinkLocalUnicast() {
				fmt.Printf("  http://%s:%d\n", ip.IP, addr.Port)
			}
		}
	} else {
		fmt.Printf("  http://%s\n", addr)
	}
	srv := &http.Server{Handler: k.handler(keys, model, temperature, q), ReadHeaderTimeout: 10 * time.Second}
	return srv.Serve(ln)
}

// handler is everything `gleip knowledge serve` answers. An empty keys file name means local use without a key.
func (k *kb) handler(keys, model string, temperature float64, q query) http.Handler {
	protect := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if keys != "" && !validKey(keys, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
				http.Error(w, "wrong or missing key", http.StatusUnauthorized)
				return
			}
			// Without a key any website could have the visitor's browser ask us: JSON forces it to request permission
			// first (which we never give), and the Host check stops DNS tricks.
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(w, "send application/json", http.StatusUnsupportedMediaType)
				return
			}
			if host, _, _ := net.SplitHostPort(r.Host); keys == "" && host != "localhost" && !net.ParseIP(host).IsLoopback() {
				http.Error(w, "unknown host", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			next(w, r)
		}
	}
	base := func(r *http.Request) string {
		scheme := "http"
		if r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		return scheme + "://" + r.Host + "/a/" + secret
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(pageHTML)
	})
	mux.HandleFunc("GET /a/{secret}/{archive}/{path...}", k.article)
	mux.HandleFunc("POST /mcp", protect(func(w http.ResponseWriter, r *http.Request) {
		msg, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reply := k.rpc(msg, base(r))
		if reply == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(reply)
	}))
	// The reply is a stream of JSON lines: the passages found, then pieces of the answer, then the verdict on its sources.
	mux.HandleFunc("POST /ask", protect(func(w http.ResponseWriter, r *http.Request) {
		var ask struct {
			Question string    `json:"question"`
			Archive  string    `json:"archive"`
			History  []message `json:"history"`
		}
		if err := json.NewDecoder(r.Body).Decode(&ask); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for i := range ask.History { // a visitor doesn't get to speak as the system
			ask.History[i].Role = []string{"user", "assistant"}[i%2]
		}
		q := q
		q.base = base(r)
		w.Header().Set("Content-Type", "application/x-ndjson")
		out := json.NewEncoder(w)
		send := func(v map[string]any) error {
			if err := out.Encode(v); err != nil {
				return err
			}
			return http.NewResponseController(w).Flush()
		}
		err := func() error {
			if ask.Question = strings.TrimSpace(ask.Question); ask.Question == "" {
				return errors.New("ask something")
			}
			if ask.Archive != "" {
				var err error
				if q.archives, err = k.resolve([]string{ask.Archive}); err != nil {
					return err
				}
			}
			hits, note, err := k.searchFollowUp(r.Context(), model, q, ask.Question, ask.History)
			if err != nil {
				return err
			}
			if err := send(map[string]any{"note": note, "passages": hits}); err != nil {
				return err
			}
			if len(hits) == 0 {
				return errors.New(nothingFound)
			}
			answer, err := k.answer(r.Context(), model, temperature, ask.Question, ask.History, hits, note, writerFunc(func(b []byte) (int, error) {
				return len(b), send(map[string]any{"text": string(b)})
			}))
			if err != nil {
				return err
			}
			cited, warning := checkCitations(answer, len(hits))
			return send(map[string]any{"cited": cited, "warning": warning})
		}()
		if err != nil && r.Context().Err() == nil {
			fmt.Fprintln(os.Stderr, "gleip knowledge serve:", err)
			send(map[string]any{"error": err.Error()})
		}
	}))
	mux.HandleFunc("POST /archives", protect(func(w http.ResponseWriter, r *http.Request) {
		all, err := k.archives()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		list := []map[string]string{}
		for _, a := range all {
			if a.state == "on" && a.done > 0 {
				list = append(list, map[string]string{"id": a.id, "title": a.title, "language": a.language, "date": a.date})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(list)
	}))
	return mux
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }
