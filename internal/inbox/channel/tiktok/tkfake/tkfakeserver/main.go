// Command tkfakeserver runs the fake TikTok API for trying the TikTok channel end to end
// without TikTok: point tiktok.api_url at http://ADDR/open_api/v1.3 and use
// http://ADDR/authorize as the inbox's authorization link.
//
// Besides the API it answers a few test endpoints:
//
//	POST /_test/customer?conversation=&user=&name=&text=[&image=1]   a customer writes to the business
//	GET  /_test/sent?conversation=                                  messages the business sent there
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"

	"github.com/abhinavxd/libredesk/internal/inbox/channel/tiktok/tkfake"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:19505", "listen address")
	hook := flag.String("hook", "http://localhost:19000/webhooks/tiktok", "Libredesk's TikTok webhook URL")
	flag.Parse()

	srv := tkfake.New()
	srv.URL = "http://" + *addr

	mux := http.NewServeMux()
	mux.HandleFunc("POST /_test/customer", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		kind, media := "text", ""
		if q.Get("image") != "" {
			// A 1x1 PNG.
			kind, media = "image", srv.AddMedia([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82"))
		}
		code, err := srv.Deliver(*hook, srv.CustomerMessage(q.Get("conversation"), q.Get("user"), q.Get("name"), kind, q.Get("text"), media))
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		writeJSON(w, map[string]int{"status": code})
	})
	mux.HandleFunc("GET /_test/sent", func(w http.ResponseWriter, r *http.Request) {
		type sent struct {
			Type  string `json:"type"`
			Text  string `json:"text"`
			Image int    `json:"image_bytes"`
		}
		out := []sent{}
		for _, m := range srv.SentTo(r.URL.Query().Get("conversation")) {
			out = append(out, sent{m.Type, m.Text, len(m.Image)})
		}
		writeJSON(w, out)
	})
	mux.Handle("/", srv)
	log.Printf("fake tiktok api on http://%s, delivering to %s", *addr, *hook)
	log.Fatal(http.ListenAndServe(*addr, mux))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
