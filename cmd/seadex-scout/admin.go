package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/access/accessadmin"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/ownersock"
)

const (
	program = "seadex-scout"
	// certificatePath is where the admin socket answers the certificate's
	// commands, beside the accounts' at accessadmin.Path.
	certificatePath = "/certificate"
	adminWait       = 30 * time.Second
	maxAdminBody    = 4 << 10
)

// The certificate's commands.
const (
	verbFingerprint  = "fingerprint"
	verbStageRoot    = "stage-root"
	verbActivateRoot = "activate-root"
)

var certificateVerbs = []accessadmin.Verb{
	{Name: verbFingerprint, Help: "Print the fingerprint of the certificate the browser shows, and of the root that signed it."},
	{Name: verbStageRoot, Help: "Make the next root and print its fingerprint. Browsers go on with the one of today."},
	{Name: verbActivateRoot, Args: "<fingerprint>", Help: "Change to the next root, once every device trusts it."},
}

func isCertificateVerb(verb string) bool {
	return slices.ContainsFunc(certificateVerbs, func(v accessadmin.Verb) bool { return v.Name == verb })
}

// certificateAsk is one certificate command, and certificateAnswer its lines
// for standard output and, in place of them, why it was refused.
type certificateAsk struct {
	Verb string `json:"verb"`
	Root string `json:"root,omitempty"`
}

type certificateAnswer struct {
	Refused string   `json:"refused,omitempty"`
	Lines   []string `json:"lines,omitempty"`
}

// certificateHandler answers the certificate's commands on the admin socket.
func certificateHandler(certs *httpserver.Certs) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, checked := ownersock.Peer(r.Context()); !checked || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var q certificateAsk
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAdminBody)).Decode(&q); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		lines, err := certificateCommand(certs, &q)
		ans := certificateAnswer{Lines: lines}
		if err != nil {
			ans = certificateAnswer{Refused: err.Error()}
		}
		verb := "unknown"
		if isCertificateVerb(q.Verb) {
			verb = q.Verb
		}
		slog.Info("admin command", "command", verb, "refused", err != nil)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ans) // the peer is gone when it fails
	})
}

func certificateCommand(certs *httpserver.Certs, q *certificateAsk) ([]string, error) {
	switch q.Verb {
	case verbFingerprint:
		return []string{"certificate " + words(certs.ServingFingerprint()), "root        " + words(certs.RootFingerprint())}, nil
	case verbStageRoot:
		next, err := certs.StageRoot()
		if err != nil {
			return nil, err
		}
		return []string{words(next)}, nil
	case verbActivateRoot:
		var root [32]byte
		given, err := hex.DecodeString(strings.ReplaceAll(q.Root, ":", ""))
		if err != nil || len(given) != len(root) {
			return nil, errors.New("give the fingerprint that stage-root printed")
		}
		copy(root[:], given)
		if err := certs.ActivateRoot(root); err != nil {
			return nil, err
		}
		return []string{"root        " + words(root)}, nil
	}
	return nil, errors.New("no such command")
}

// words is a fingerprint as browsers show it.
func words(sum [32]byte) string {
	pairs := make([]string, len(sum))
	for i, b := range sum {
		pairs[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(pairs, ":")
}

// listenAdmin binds the admin socket; it is nil, with an ERROR, when it
// cannot, and the daemon runs on without it.
func listenAdmin(path string) net.Listener {
	ln, err := ownersock.Listen(ownersock.Config{Path: path})
	if err != nil {
		slog.Error("the admin socket is unavailable, so seadex-scout admin cannot reach this daemon", "path", path, "error", err)
		return nil
	}
	return ln
}

// serveAdmin answers the admin commands over re on ln in a goroutine until ctx
// ends; the returned channel closes when it returns, at once when ln is nil.
func serveAdmin(ctx context.Context, ln net.Listener, re *reach) <-chan struct{} {
	done := make(chan struct{})
	if ln == nil {
		close(done)
		return done
	}
	mux := http.NewServeMux()
	mux.Handle(accessadmin.Path, accessadmin.Handler(accessadmin.Config{Accounts: re.accounts, Program: program}))
	mux.Handle(certificatePath, certificateHandler(re.certs))
	srv := httpserver.New(mux)
	srv.ConnContext = ownersock.ConnContext
	go func() {
		defer close(done)
		if err := httpserver.Run(ctx, srv, ln); err != nil && ctx.Err() == nil {
			slog.Error("the admin socket stopped before shutdown", "error", err)
		}
	}()
	return done
}

// runAdminClient runs `seadex-scout admin` against the daemon behind socket:
// 0 once it is done, 1 for a refusal or a daemon that does not answer, 2 for
// arguments that make no command.
func runAdminClient(ctx context.Context, args []string, socket string, out, errs io.Writer) int {
	switch {
	case len(args) == 0 || args[0] == "help":
		printAdminHelp(out)
		return 0
	case !isCertificateVerb(args[0]):
		if !accessadmin.Has(args[0]) {
			_, _ = fmt.Fprintf(errs, "%s: there is no such admin command\n\n", program)
			printAdminHelp(errs)
			return 2
		}
		return accessadmin.Run(ctx, accessadmin.Command{Stdout: out, Stderr: errs, Program: program, Socket: socket, Args: args})
	}
	q := certificateAsk{Verb: args[0]}
	if want := map[bool]int{false: 1, true: 2}[q.Verb == verbActivateRoot]; len(args) != want {
		printAdminHelp(errs)
		return 2
	}
	if q.Verb == verbActivateRoot {
		q.Root = args[1]
	}
	ans, err := askCertificate(ctx, socket, &q)
	switch {
	case err != nil:
		_, _ = fmt.Fprintf(errs, "%s: %v\n", program, err)
		return 1
	case ans.Refused != "":
		_, _ = fmt.Fprintf(errs, "%s: %s\n", program, ans.Refused)
		return 1
	}
	for _, line := range ans.Lines {
		_, _ = fmt.Fprintln(out, line)
	}
	return 0
}

func askCertificate(ctx context.Context, socket string, q *certificateAsk) (certificateAnswer, error) {
	var ans certificateAnswer
	ctx, cancel := context.WithTimeout(ctx, adminWait)
	defer cancel()
	body, err := json.Marshal(q)
	if err != nil {
		return ans, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://admin"+certificatePath, bytes.NewReader(body))
	if err != nil {
		return ans, err
	}
	resp, err := ownersock.Client(socket).Do(req)
	if err != nil {
		if oe, ok := errors.AsType[*ownersock.Error](err); ok {
			return ans, errors.New(oe.Hint)
		}
		return ans, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ans, fmt.Errorf("the daemon answered %s", resp.Status)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, maxAdminBody)).Decode(&ans)
	return ans, err
}

func printAdminHelp(w io.Writer) {
	for _, v := range slices.Concat(accessadmin.Verbs(), certificateVerbs) {
		_, _ = fmt.Fprintf(w, "%s admin %s\n    %s\n", program, strings.TrimSpace(v.Name+" "+v.Args), v.Help)
	}
}
