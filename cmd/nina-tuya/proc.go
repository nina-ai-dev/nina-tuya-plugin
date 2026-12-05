//go:build !wasip1

package main

import (
	"log"
	"net/http"
)

// main: the plugin as its own process (Nina's supervisor starts it; its MCP and its card's calls on a port).
func main() {
	p, mux, loop := setup()
	go loop()
	addr := env("NINA_PLUGIN_LISTEN", "127.0.0.1:8793")
	log.Printf("nina-tuya: MCP and its card's calls at http://%s; her panel %s", addr, p.Nina.URL)
	log.Fatal(http.ListenAndServe(addr, mux))
}
