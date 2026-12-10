package main

import (
	"log"
	"net/http"
	"os"

	"github.com/Mashrafi-Elahi/night-watch/internal/api"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	srv := &http.Server{Addr: "0.0.0.0:" + port, Handler: api.NewHandler()}
	log.Printf("night-watch listening on %s", srv.Addr)
	log.Fatal(srv.ListenAndServe())
}
