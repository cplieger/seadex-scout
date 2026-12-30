package server

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/live"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

type none = httpwire.None

// streamsInTotal caps the open event streams of all callers together; access
// caps those of one session or key.
const streamsInTotal = 64

// newAPI binds the product table to its handlers behind access's guard, and
// answers the names of the credentials its rows take.
func newAPI(cfg *Config, log *slog.Logger) (*httpwire.API, httpserver.CredentialNames, error) {
	none := httpserver.CredentialNames{}
	guard, err := accesswire.New(accesswire.Config{Accounts: cfg.People.Service, Audit: signin.Audit(log), Logger: log})
	if err != nil {
		return nil, none, err
	}
	rate, err := httpserver.NewKeyedRateLimiter(httpserver.KeyedRate{})
	if err != nil {
		return nil, none, err
	}
	table, err := wirespec.Table(guard, rate)
	if err != nil {
		return nil, none, err
	}
	api, err := httpwire.New(table, bindings(&cfg.Deps, &binder{rows: rowsOf(table), hold: cfg.Hold}, log),
		httpwire.WithGuard(guard),
		httpwire.WithHold(streamCap()),
		httpwire.WithCursorOwner(func(p httpwire.Principal) string { return cmp.Or(p.Hint(), p.Credential()) }),
		httpwire.WithKeyRate(rate),
		httpwire.WithSealer(cfg.Keys),
		httpwire.WithSchema(wirespec.ProductDocument()),
		httpwire.WithReference(wirespec.ReferencePage()),
		httpwire.WithAppVersion(cfg.Version),
		httpwire.WithLogger(log))
	return api, table.CredentialNames(), err
}

// streamCap admits streamsInTotal streams at once.
func streamCap() func(*http.Request) (func(), *httpwire.Error) {
	open := make(chan struct{}, streamsInTotal)
	return func(*http.Request) (func(), *httpwire.Error) {
		select {
		case open <- struct{}{}:
			return func() { <-open }, nil
		default:
			return nil, &httpwire.Error{Code: wire.CodeHeldLimit, Message: "too many event streams are open"}
		}
	}
}

// rowsOf indexes t's own rows by name.
func rowsOf(t *httpwire.Table) map[string]*httpwire.Endpoint {
	out := make(map[string]*httpwire.Endpoint, len(t.Endpoints))
	for i := range t.Endpoints {
		out[t.Endpoints[i].Name] = &t.Endpoints[i]
	}
	return out
}

// binder binds the product rows over the table's owner sets. In the hold
// state every one of them answers that the store cannot be opened.
type binder struct {
	rows map[string]*httpwire.Endpoint
	hold store.Reason
}

// bindJSON binds the JSON row name to h. A write acts for the admitted
// caller, and a refusal carrying field errors answers its owner code with
// them, which httpwire's own owner mapping drops.
func bindJSON[P, Q, B, R any](b *binder, name string, h httpwire.Handler[P, Q, B, none, R]) httpwire.Binding {
	ep := b.rows[name]
	return httpwire.Bind(name, func(ctx context.Context, c httpwire.Call[P, Q, B, none]) (R, error) {
		var zero R
		if b.hold != "" {
			return zero, holdRefusal(b.hold)
		}
		if ep.Method != http.MethodGet {
			ctx = store.WithActor(ctx, actorOf(ctx))
		}
		resp, err := h(ctx, c)
		if fields := refusalFields(err); len(fields) > 0 {
			if e := ownerRefusal(ep.Owners, err); e != nil {
				e.Fields = fields
				return resp, e
			}
		}
		return resp, err
	})
}

// bindRaw binds the Raw row name to a producer.
func bindRaw[Q any](b *binder, name string, p func(http.ResponseWriter, *http.Request, httpwire.Call[none, Q, none, none]) error) httpwire.Binding {
	return httpwire.BindProducer(name, func(w http.ResponseWriter, r *http.Request, c httpwire.Call[none, Q, none, none]) error {
		if b.hold != "" {
			return holdRefusal(b.hold)
		}
		return p(w, r, c)
	})
}

// ownerRefusal is the refusal of the first owner sentinel err wraps, in the
// row's order as httpwire matches them, or nil.
func ownerRefusal(owners []*httpwire.Owner, err error) *httpwire.Error {
	for _, o := range owners {
		for _, oc := range o.Codes {
			if errors.Is(err, oc.Err) {
				return &httpwire.Error{Code: oc.Code, Message: oc.Err.Error()}
			}
		}
	}
	return nil
}

// refusalFields is the field errors a settings or override refusal in err
// carries, none for any other error.
func refusalFields(err error) []errcode.Field {
	if ie, ok := errors.AsType[*settings.InvalidError](err); ok {
		return ie.Fields
	}
	if fe, ok := errors.AsType[*overrides.FileError](err); ok {
		return fileFields(fe)
	}
	if oe, ok := errors.AsType[*mapping.OverrideError](err); ok {
		return []errcode.Field{{Path: fieldPath(overrideRecord, oe.Field), Code: oe.Code}}
	}
	return nil
}

// The body fields an override refusal is named under: a save's or
// preview's record, an import's file.
const (
	overrideRecord = "record"
	overrideFile   = "overrides"
)

// fileFields names each record an import refused by its index in the file;
// a file refused whole is one field, the file.
func fileFields(fe *overrides.FileError) []errcode.Field {
	if len(fe.Records) == 0 {
		return []errcode.Field{{Path: overrideFile, Code: errcode.FieldMalformed}}
	}
	out := make([]errcode.Field, len(fe.Records))
	for i, r := range fe.Records {
		out[i] = errcode.Field{Path: fieldPath(overrideFile+"["+strconv.Itoa(r.Index)+"]", r.Field), Code: r.Code}
	}
	return out
}

// fieldPath is field under at, or at when field is not a member errcode's
// path grammar holds: a record's keys are the client's text.
func fieldPath(at, field string) string {
	if p := at + "." + field; field != "" && (errcode.Field{Path: p, Code: errcode.FieldMalformed}).Valid() {
		return p
	}
	return at
}

// bindStream binds the Stream row name to l's event stream, whose frames of
// the security log a person alone gets.
func bindStream(b *binder, name string, l *live.Live) httpwire.Binding {
	return httpwire.BindStream(name, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b.hold != "" {
			writeError(w, r, holdRefusal(b.hold))
			return
		}
		p, _ := accesswire.Principal(r.Context())
		l.Serve(w, r, p.IsSession())
	}))
}

// writeError answers e through the catalog outside the product API; the
// catalog puts its code on the request's access-log line.
func writeError(w http.ResponseWriter, r *http.Request, e *httpwire.Error) {
	wirespec.Catalog.WriteError(w, r, e)
}

// Responder answers a refusal go/httpserver raises for another handler, the
// web UI's, as the app's own routes answer: in the error envelope at the
// code's catalog status, which wins over the status passed.
func Responder() httpserver.ErrorResponder {
	return func(w http.ResponseWriter, r *http.Request, _ int, code errcode.Code, msg string) {
		writeError(w, r, &httpwire.Error{Code: code, Message: msg})
	}
}
