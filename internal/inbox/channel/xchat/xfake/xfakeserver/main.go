//go:build xchat && cgo && (linux || darwin) && (amd64 || arm64)

// Command xfakeserver runs the fake X API for trying the X channel end to end without X:
// point x.api_url and x.authorize_url of a Libredesk built with `make build-xchat` at it.
//
// Besides the X API it answers a few test endpoints:
//
//	GET  /_test/business              the business account's id, username and exported keys
//	POST /_test/customer?from=&name=&username=&text=   a customer writes to the business
//	GET  /_test/sent?to=              messages the business sent, as the customer decrypted them
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"sync"

	"github.com/abhinavxd/libredesk/internal/inbox/channel/xchat/xfake"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:19504", "listen address")
	flag.Parse()
	// The SDK's feature switches are read from this server too, not from X.
	if os.Getenv("CHAT_XDK_API_BASE_URL") == "" {
		_ = os.Setenv("CHAT_XDK_API_BASE_URL", "http://"+*addr+"/")
	}

	srv, err := xfake.New("1000", "tienda")
	if err != nil {
		log.Fatal(err)
	}
	var mu sync.Mutex
	parties := map[string]*xfake.Party{}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /_test/business", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{
			"id":          srv.Business.ID,
			"username":    srv.Business.Username,
			"key_blob":    base64.StdEncoding.EncodeToString(srv.Business.KeyBlob()),
			"key_version": srv.Business.KeyVersion(),
		})
	})
	mux.HandleFunc("POST /_test/customer", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		p := parties[q.Get("from")]
		if p == nil {
			p, err = srv.AddParty(q.Get("from"), q.Get("name"), q.Get("username"))
			if err != nil {
				mu.Unlock()
				http.Error(w, err.Error(), 500)
				return
			}
			parties[p.ID] = p
		}
		mu.Unlock()
		body, err := srv.CustomerMessage(p, q.Get("text"))
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		var hook string
		for _, u := range srv.Webhooks {
			hook = u
		}
		if hook == "" {
			http.Error(w, "no webhook registered", 409)
			return
		}
		code, err := srv.Deliver(hook, body)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		writeJSON(w, map[string]int{"status": code})
	})
	mux.HandleFunc("GET /_test/sent", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, srv.SentTo(r.URL.Query().Get("to")))
	})
	mux.Handle("/", srv)
	log.Printf("fake X API on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
