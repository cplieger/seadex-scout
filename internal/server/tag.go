package server

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// rowTag is the If-Match tag of a row at version in the store open whose
// epoch is given: "<16 hex>.<version>", the hex being the first 8 bytes of
// SHA-256 over "httpwire tag\x00" and the epoch, the shape bolttable's
// settingstore answers. Every open draws a new epoch, so a tag read before
// a restart or a restore never matches after it.
func rowTag(epoch string, version uint64) string {
	return openToken(epoch) + "." + strconv.FormatUint(version, 10)
}

// openToken is the store open's half of a tag and of a list cursor's place.
func openToken(epoch string) string {
	h := sha256.New()
	h.Write([]byte("httpwire tag\x00"))
	h.Write([]byte(epoch))
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// tagged is the version tag names under the store's open, refused
// stale_version when tag is not rowTag of this open at that version. The
// store is opened once before the server starts, so the open half checked
// here is the open every save's transaction runs on, and the save compares
// the version half in its transaction.
func (rd *Reads) tagged(tag string) (uint64, error) {
	_, v, _ := strings.Cut(tag, ".")
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil || rowTag(rd.Store.Epoch(), n) != tag {
		return 0, &httpwire.Error{Code: wire.CodeStaleVersion, Message: "If-Match names no tag this row answers now"}
	}
	return n, nil
}
