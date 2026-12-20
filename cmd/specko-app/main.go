package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

func protectedToken(t string) bool {
	return len(t) >= 32 && len(t) <= 512 && strings.IndexFunc(t, func(r rune) bool { return r < 33 || r > 126 }) == -1
}

func run(args []string) error {
	if len(args) == 0 && os.Getenv("SPECKO_PAIRS") != "" {
		return runHosted()
	}
	f := flag.NewFlagSet("specko-app", flag.ContinueOnError)
	conf := f.String("config", "", "operator JSON configuration")
	keyFile := f.String("key", "", "path to GitHub App RSA private key")
	listen := f.String("listen", "127.0.0.1:8080", "listen address")
	cert := f.String("tls-cert", "", "TLS certificate file")
	tlsKey := f.String("tls-key", "", "TLS key file")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *conf == "" || *keyFile == "" {
		return errors.New("provide -config and -key (see -help)")
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return errors.New("listen address must include a port")
	}
	loopback := net.ParseIP(host).IsLoopback()
	if (*cert == "") != (*tlsKey == "") || (!loopback && *cert == "") {
		return errors.New("non-loopback listeners require TLS; use both -tls-cert and -tls-key")
	}
	c, err := readConfig(*conf)
	if err != nil {
		return err
	}
	read, write := os.Getenv("SPECKO_APP_READ_TOKEN"), os.Getenv("SPECKO_APP_WRITE_TOKEN")
	writes := c.Application.WriteBranch != "" || c.Lore.WriteBranch != ""
	if !protectedToken(read) || (writes && (!protectedToken(write) || tokenMatches(write, read))) || (!writes && write != "") {
		return errors.New("configure a strong read token and, when writes are enabled, a separate strong write token")
	}
	b, err := os.ReadFile(*keyFile)
	if err != nil {
		return errors.New("cannot open GitHub App private key")
	}
	k, err := parseKey(b)
	if err != nil {
		return err
	}
	s := service{cfg: c, gh: newGitHub(c, k)}
	handler := s.handler(read, write)
	if c.Sync != nil {
		secret, review := os.Getenv("SPECKO_WEBHOOK_SECRET"), os.Getenv("SPECKO_REVIEW_TOKEN")
		if !protectedToken(secret) || !protectedToken(review) || secret == review || secret == read || secret == write || review == read || review == write {
			return errors.New("sync requires distinct strong webhook and review secrets")
		}
		queue, err := openQueue(os.Getenv("SPECKO_SYNC_DIR"))
		if err != nil {
			return err
		}
		s.approvalKey = []byte(review)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go queue.run(ctx, s.process)
		handler = s.syncHandler(handler, secret, review, queue.add)
	}
	httpServer := http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      50 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if *cert != "" {
		return httpServer.ListenAndServeTLS(*cert, *tlsKey)
	}
	return httpServer.ListenAndServe()
}

func main() {
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "specko-app:", err)
		os.Exit(1)
	}
}
