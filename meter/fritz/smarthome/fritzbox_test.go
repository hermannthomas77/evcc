package smarthome

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

const (
	testAIN     = "15282 0908153"
	fullUnit    = `{"isConnected":true,"interfaces":{"multimeterInterface":{"state":"valid","power":2754950,"energy":4702936}},"statistics":{"powers":[{"interval":10,"statisticsState":"valid","period":"hour","values":[2754950]}],"energies":[{"interval":900,"period":"day","values":[817,233]},{"interval":2678400,"period":"twoYears","values":[188117,562746]}]}}`
	sidTemplate = `<SessionInfo><SID>%s</SID><Challenge>1234567z</Challenge></SessionInfo>`
	invalidSID  = "0000000000000000"
	firstSID    = "1111111111111111"
	secondSID   = "2222222222222222"
)

// fritzbox simulates the login and smarthome REST API of a Fritzbox
type fritzbox struct {
	mu      sync.Mutex
	unit    string
	valid   map[string]bool
	logins  int
	renews  int
	rejects int
}

func newFritzbox(unit string) (*fritzbox, *httptest.Server) {
	fb := &fritzbox{unit: unit, valid: make(map[string]bool)}
	return fb, httptest.NewServer(fb)
}

func (fb *fritzbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fb.mu.Lock()
	defer fb.mu.Unlock()

	q := r.URL.Query()

	switch {
	case r.URL.Path == "/login_sid.lua" && q.Has("response"):
		fb.logins++
		sid := firstSID
		if fb.logins > 1 {
			sid = secondSID
		}
		fb.valid[sid] = true
		fmt.Fprintf(w, sidTemplate, sid)

	case r.URL.Path == "/login_sid.lua" && q.Has("sid"):
		fb.renews++
		sid := q.Get("sid")
		if !fb.valid[sid] {
			// the Fritzbox ends all sessions of the client on an invalid session id
			clear(fb.valid)
			sid = invalidSID
		}
		fmt.Fprintf(w, sidTemplate, sid)

	case r.URL.Path == "/login_sid.lua":
		fmt.Fprintf(w, sidTemplate, invalidSID)

	default:
		sid := strings.TrimPrefix(r.Header.Get("Authorization"), "AVM-SID ")
		if !fb.valid[sid] {
			fb.rejects++
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		switch {
		case r.URL.Path == "/api/v0/smarthome/overview/devices":
			_ = json.NewEncoder(w).Encode([]Device{{AIN: testAIN, UnitUids: []string{testAIN + "-1", testAIN + "-2"}}})
		case strings.HasPrefix(r.URL.Path, "/api/v0/smarthome/overview/units/"):
			_, _ = w.Write([]byte(fb.unit))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}
