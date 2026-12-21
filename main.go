package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
)

func main() {
	var err error
	switch {
	case len(os.Args) == 1:
		err = runGateway()
	case len(os.Args) == 2 && os.Args[1] == "runner":
		err = runWorker()
	case len(os.Args) == 4 && os.Args[1] == "request-push":
		err = requestPush(os.Args[2], os.Args[3])
	case len(os.Args) == 2 && os.Args[1] == "agent-instructions":
		err = writeAgentInstructions(os.Stdout, instructionsDir)
	case len(os.Args) == 2 && os.Args[1] == "network":
		err = showNetwork(false)
	case len(os.Args) == 3 && os.Args[1] == "network" && os.Args[2] == "--preview-url":
		err = showNetwork(true)
	default:
		err = errors.New("usage: conti [runner | request-push TARGET BRANCH | agent-instructions | network [--preview-url]]")
	}
	if err != nil {
		log.Fatal(err)
	}
}

func randomID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(bytes[:])
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("response: %v", err)
	}
}

func fail(w http.ResponseWriter, status int, message string) {
	jsonResponse(w, status, map[string]string{"error": message})
}

func readJSON(w http.ResponseWriter, r *http.Request, dest any, limit int64) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("expected a single JSON value")
	}
	return nil
}
