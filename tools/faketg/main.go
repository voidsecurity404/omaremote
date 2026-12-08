// Command faketg runs the fake Telegram Bot API for manual and browser tests:
//
//	go run ./tools/faketg -addr 127.0.0.1:8081 -token 123456:TEST...
//
// Control endpoints: GET /_test/calls?since=N, POST /_test/text {"user","text"},
// POST /_test/callback {"user","data"}.
package main

import (
	"flag"
	"log"
	"net/http"

	"omaremote/internal/faketg"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8081", "listen address")
	token := flag.String("token", "", "bot token the fake accepts")
	flag.Parse()
	if *token == "" {
		log.Fatal("-token is required")
	}
	log.Printf("fake Telegram API on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, faketg.New(*token)))
}
