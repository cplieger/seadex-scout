package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/live"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

type none = httpwire.None

// newAPI binds the product table to its handlers behind the guard over
// cfg.Auth.
func newAPI(cfg *Config, log *slog.Logger) (*httpwire.API, error) {
	keyRate, err := httpserver.NewKeyedRateLimiter(httpserver.KeyedRate{})
	if err != nil {
		return nil, err
	}
	table := wirespec.Product()
	g := NewGuard(cfg.Auth, log)
	return httpwire.New(table, bindings(&cfg.Deps, rowsOf(table), g.requirePerson, log),
		httpwire.WithGuard(g),
		httpwire.WithOrigins(origins(cfg.Auth)),
		httpwire.WithCursorOwner(cursorOwner),
		httpwire.WithKeyRate(keyRate),
		httpwire.WithSchema(wirespec.ProductDocument()),
		httpwire.WithReference(wirespec.ReferencePage()),
		httpwire.WithLogger(log))
}

// origins is t's Origins in httpwire's form, none with no account side.
func origins(t *AuthTree) func() []string {
	return func() []string {
		if t == nil || t.Origins == nil {
			return nil
		}
		listed := t.Origins()
		out := make([]string, len(listed))
		for i, o := range listed {
			out[i] = o.String()
		}
		return out
	}
}

// rowsOf indexes t's rows by name.
func rowsOf(t *httpwire.Table) map[string]*httpwire.Endpoint {
	out := make(map[string]*httpwire.Endpoint, len(t.Endpoints))
	for i := range t.Endpoints {
		out[t.Endpoints[i].Name] = &t.Endpoints[i]
	}
	return out
}

// binder binds the product rows over the table's owner sets.
type binder struct {
	rows map[string]*httpwire.Endpoint
	keys KeyLister
}

// bindJSON binds the JSON row name to h. A write acts for the admitted
// principal, and a refusal carrying field errors answers its owner code with
// them, which httpwire's own owner mapping drops.
func bindJSON[P, Q, B, R any](b *binder, name string, h httpwire.Handler[P, Q, B, none, R]) httpwire.Binding {
	ep := b.rows[name]
	var owners []*httpwire.Owner
	write := false
	if ep != nil {
		owners, write = ep.Owners, ep.Method != http.MethodGet
	}
	return httpwire.Bind(name, func(ctx context.Context, c httpwire.Call[P, Q, B, none]) (R, error) {
		if write {
			ctx = store.WithActor(ctx, actorOf(ctx, principalFrom(ctx), b.keys))
		}
		resp, err := h(ctx, c)
		if err == nil {
			return resp, nil
		}
		if fields := refusalFields(err); len(fields) > 0 {
			if e := ownerRefusal(owners, err); e != nil {
				e.Fields = fields
				return resp, e
			}
		}
		return resp, err
	})
}

// bindRaw binds the Raw row name to a producer whose owner refusals it
// writes, since a producer's returned error answers internal_error.
func bindRaw(b *binder, name string, p func(w http.ResponseWriter, r *http.Request) error) httpwire.Binding {
	var owners []*httpwire.Owner
	if ep := b.rows[name]; ep != nil {
		owners = ep.Owners
	}
	return httpwire.BindProducer(name, func(w http.ResponseWriter, r *http.Request) error {
		err := p(w, r)
		if err == nil {
			return nil
		}
		if e := ownerRefusal(owners, err); e != nil {
			wirespec.Catalog.WriteError(w, r, e)
			return nil
		}
		return err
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
// carries, none for any other error. A field the domain names with no path
// refuses the whole body, which the wire names by its code alone.
func refusalFields(err error) []errcode.Field {
	if ie, ok := errors.AsType[*settings.InvalidError](err); ok {
		out := make([]errcode.Field, 0, len(ie.Fields))
		for _, f := range ie.Fields {
			if f.Path != "" {
				out = append(out, errcode.Field{Path: f.Path, Code: domainFieldCode(f.Code)})
			}
		}
		return out
	}
	if fe, ok := errors.AsType[*overrides.FileError](err); ok {
		return fileFields(fe)
	}
	if oe, ok := errors.AsType[*mapping.OverrideError](err); ok {
		return []errcode.Field{{Path: fieldPath(overrideRecord, oe.Field), Code: domainFieldCode(oe.Code)}}
	}
	return nil
}

// domainFieldCode is the errcode field code a settings or override field
// code answers on the wire, which takes errcode's eight alone.
func domainFieldCode(code string) errcode.Code {
	switch code {
	case settings.CodeRequired:
		return errcode.FieldRequired
	case settings.CodeOutOfRange, settings.CodeTooMany, settings.CodeTooLong:
		return errcode.FieldRange
	case settings.CodeUnknown:
		return errcode.FieldEnum
	case settings.CodeDuplicate:
		return errcode.FieldDuplicate
	default:
		return errcode.FieldMalformed
	}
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
		out[i] = errcode.Field{Path: fieldPath(overrideFile+"["+strconv.Itoa(r.Index)+"]", r.Field), Code: domainFieldCode(r.Code)}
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

// bindStream binds the Stream row name to l's event stream, served to the
// principal the guard admitted. A nil l answers 404 not_found.
func bindStream(name string, l *live.Live) httpwire.Binding {
	return httpwire.BindStream(name, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if l == nil {
			wirespec.Catalog.WriteError(w, r, &httpwire.Error{Code: wire.CodeNotFound, Message: "no live feed"})
			return
		}
		l.Serve(w, r, principalFrom(r.Context()))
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
