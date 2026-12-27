package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"syscall"
	"time"
)

// Request is one parsed admin subcommand.
type Request struct {
	Command string
	// KeepKeys is temporary-password's --keep-keys.
	KeepKeys bool
}

// ParseArgs is the one rule for the arguments after `admin`:
// `temporary-password [--keep-keys]` or `setup-token`.
func ParseArgs(args []string) (Request, error) {
	switch {
	case len(args) == 1 && (args[0] == TemporaryPassword || args[0] == SetupToken):
		return Request{Command: args[0]}, nil
	case len(args) == 2 && args[0] == TemporaryPassword && args[1] == "--keep-keys":
		return Request{Command: TemporaryPassword, KeepKeys: true}, nil
	}
	return Request{}, fmt.Errorf("unknown admin arguments %q: valid are temporary-password [--keep-keys] and setup-token", args)
}

// Terminal is the CLI's output streams.
type Terminal struct {
	Out, Err io.Writer
}

// Stdio is the process's standard streams.
func Stdio() Terminal { return Terminal{Out: os.Stdout, Err: os.Stderr} }

// The client's limits. clientTimeout outlasts the server's write timeout,
// so a slow command ends with the server's answer.
const (
	clientTimeout = 2 * time.Minute
	maxAnswer     = 64 << 10
)

// Run sends req to the daemon on socket and prints its answer: exit 0 when
// the command is done, 1 otherwise. The secret a command answers, a
// temporary password or a setup token, is the only thing on stdout; what
// temporary-password did goes to stderr.
func Run(ctx context.Context, socket string, req Request, t Terminal) int {
	c := &client{socket: socket, http: &http.Client{Timeout: clientTimeout, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}}}
	var body any
	if req.Command == TemporaryPassword {
		body = &temporaryRequest{KeepKeys: req.KeepKeys}
	}
	a, ok := c.post(ctx, req.Command, body, t)
	if !ok {
		return 1
	}
	if a.Message != "" {
		fmt.Fprintln(t.Err, a.Message)
	}
	fmt.Fprintln(t.Out, a.Token)
	return 0
}

type client struct {
	http   *http.Client
	socket string
}

// post sends command with body and decodes the answer; ok is a 200. Every
// other outcome is printed to t.Err.
func (c *client) post(ctx context.Context, command string, body any, t Terminal) (answer, bool) {
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			fmt.Fprintln(t.Err, "could not encode the request:", err)
			return answer{}, false
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://admin/"+command, bytes.NewReader(b))
	if err != nil {
		fmt.Fprintln(t.Err, "could not build the request:", err)
		return answer{}, false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		fmt.Fprintln(t.Err, c.unreachable(command, err))
		return answer{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	var a answer
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(&a); err != nil {
		fmt.Fprintf(t.Err, "the daemon answered %d with a body this build cannot read: %v\n", resp.StatusCode, err)
		return answer{}, false
	}
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(t.Err, a.Message)
		return a, false
	}
	return a, true
}

// unreachable is the sentence for a request that reached no daemon. An
// owner-only socket refuses another uid with EACCES.
func (c *client) unreachable(command string, err error) string {
	switch {
	case errors.Is(err, syscall.EACCES):
		return "the admin socket " + c.socket + " refused this user: run `docker exec --user <PUID>:<PGID> <container> seadex-scout admin " + command + "`"
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ECONNREFUSED):
		return "no seadex-scout daemon is listening on " + c.socket + ": start the container, then run `docker exec <container> seadex-scout admin " + command + "`"
	default:
		return "could not reach the seadex-scout daemon on " + c.socket + ": " + err.Error()
	}
}
