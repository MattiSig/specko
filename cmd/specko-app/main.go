package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type accessRole uint8

const (
	noAccess accessRole = iota
	readAccess
	writeAccess
)

type roleKey struct{}

func protectedToken(t string) bool {
	return len(t) >= 32 && len(t) <= 512 && strings.IndexFunc(t, func(r rune) bool { return r < 33 || r > 126 }) == -1
}

func tokenMatches(got, expected string) bool {
	return expected != "" && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

func addAppTool[In, Out any](server *mcp.Server, name, description string, readOnly bool, fn func(context.Context, In) (Out, error)) {
	tool := &mcp.Tool{Name: name, Description: description}
	if readOnly {
		tool.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
	}
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		out, err := fn(ctx, in)
		return nil, out, err
	})
}

func (s service) server(writable bool) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "specko-app", Version: "0.1.0"}, nil)
	addAppTool(server, "repository_head", "Read the head of the configured read or write branch for the application or Lore repository.", true, s.head)
	addAppTool(server, "read_application", "Read one text file at a verified exact application commit.", true, s.readApp)
	addAppTool(server, "read_lore", "Read one Markdown file from the exact code checkpoint or effective deployment/publication snapshot.", true, s.readLore)
	if writable && s.cfg.Application.WriteBranch != "" {
		addAppTool(server, "write_application", "Commit the submitted batch of text files to the configured application branch, only if its head still matches. This may trigger ordinary GitHub push automation.", false,
			func(ctx context.Context, in writeInput) (writeResult, error) {
				return s.writeRepo(ctx, s.cfg.Application, in, "")
			})
	}
	if writable && s.cfg.Lore.WriteBranch != "" {
		addAppTool(server, "checkpoint_lore", "Commit the submitted Markdown files (or an empty exact binding) to the configured Lore branch. Does not publish or change deployment pins.", false,
			func(ctx context.Context, in checkpointInput) (writeResult, error) {
				if !shaPattern.MatchString(in.Code) {
					return writeResult{}, errors.New("an exact application SHA is required for a Lore checkpoint")
				}
				return s.writeRepo(ctx, s.cfg.Lore, in.Write, in.Code)
			})
	}
	return server
}

func (s service) handler(readToken, writeToken string) http.Handler {
	readServer := s.server(false)
	writeServer := s.server(true)
	stream := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		if r.Context().Value(roleKey{}) == writeAccess {
			return writeServer
		}
		return readServer
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: 1 << 20, PropagateRequestCancellation: true})
	protected := http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var role accessRole
		values := r.Header.Values("Authorization")
		if len(values) == 1 {
			if t, ok := strings.CutPrefix(values[0], "Bearer "); ok {
				switch {
				case tokenMatches(t, writeToken):
					role = writeAccess
				case tokenMatches(t, readToken):
					role = readAccess
				}
			}
		}
		if role == noAccess {
			w.Header().Set("WWW-Authenticate", `Bearer realm="specko-app"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		stream.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), roleKey{}, role)))
	}))
	mux := http.NewServeMux()
	mux.Handle("/mcp", protected)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func readConfig(path string) (config, error) {
	var c config
	f, err := os.Open(path)
	if err != nil {
		return c, errors.New("cannot open server configuration")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	if err != nil || len(b) > 64<<10 {
		return c, errors.New("invalid or oversized server configuration")
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	if err = d.Decode(&c); err != nil || d.Decode(new(any)) != io.EOF {
		return c, errors.New("configuration must be a single valid JSON object with supported fields")
	}
	return c, c.validate()
}

func run(args []string) error {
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
	httpServer := http.Server{Addr: *listen, Handler: s.handler(read, write), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 50 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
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
