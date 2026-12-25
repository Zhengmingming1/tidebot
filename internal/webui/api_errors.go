package webui

import (
	"errors"

	"encoding/json"

	"io"

	"net/http"

	"regexp"

	"strings"
)

var (
	reUSDCap   = regexp.MustCompile(`daily (USD|CNY) cap reached \(([\d.]+)/([\d.]+)\)`)
	reTokenCap = regexp.MustCompile(`daily token cap reached \((\d+)/(\d+)\)`)
	reUSDHeld  = regexp.MustCompile(`daily (USD|CNY) cap held by (\d+) running \(([\d.]+)\+([\d.]+)/([\d.]+)\)`)
)

// parseHeldDetail reads a "held by runs going" refusal: how much they hold and how many.
func parseHeldDetail(d string) (held, n string) {
	if m := reUSDHeld.FindStringSubmatch(d); m != nil {
		return curSym(m[1]) + m[4], m[2]
	}
	return "", ""
}

func curSym(c string) string {
	if c == "CNY" {
		return "¥"
	}
	return "$"
}

// parseBudgetDetail turns the stored English breach text into a code + numbers.
func parseBudgetDetail(d string) (code, used, limit string) {
	if m := reUSDCap.FindStringSubmatch(d); m != nil {
		sym := "$"
		if m[1] == "CNY" {
			sym = "¥"
		}
		return "usd_cap", sym + m[2], sym + m[3]
	}
	if m := reTokenCap.FindStringSubmatch(d); m != nil {
		return "token_cap", m[1], m[2]
	}
	if m := reUSDHeld.FindStringSubmatch(d); m != nil {
		return "held", curSym(m[1]) + m[3], curSym(m[1]) + m[5]
	}
	if strings.HasSuffix(d, "daily USD cap reached") || strings.HasSuffix(d, "daily CNY cap reached") {
		return "usd_cap_plain", "", ""
	}
	if strings.HasSuffix(d, "daily token cap reached") {
		return "token_cap_plain", "", ""
	}
	if strings.HasSuffix(d, "token budget held by running tasks") {
		return "token_held", "", ""
	}
	if strings.Contains(d, "remaining daily budget is zero") {
		return "zero", "", ""
	}
	return "", "", ""
}

// ErrProposalStale: skills.promote would replace a current version the owner
// did not confirm (it changed since the proposal was made, or since the
// confirmation named it).
var ErrProposalStale = errors.New("the skill's current version changed since this version was made")

func (s *Server) handleExt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if s.deps.Ext == nil {
		writeErr(w, http.StatusNotFound, "not available")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	out, err := s.deps.Ext(r.Context(), strings.TrimPrefix(r.URL.Path, "/api/rpc/"), json.RawMessage(raw))
	if err != nil {
		if errors.Is(err, ErrProposalStale) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "proposal_stale"})
			return
		}
		// A coded client error keeps its status and code, so the page can say what
		// happened (401 stays the sign-in answer; 5xx would read as a server fault).
		var ce *CapabilityError
		if errors.As(err, &ce) && ce.Status >= 400 && ce.Status < 500 && ce.Status != http.StatusUnauthorized {
			writeJSON(w, ce.Status, map[string]string{"code": ce.Code, "error": ce.Message})
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

// answerSameDTO points the run page at the earlier run with the same final answer.
type answerSameDTO struct {
	RunID string `json:"run_id"`
	At    string `json:"at"`
}
