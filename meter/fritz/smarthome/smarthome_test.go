package smarthome

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testAIN     = "15282 0908153"
	fullUnit    = `{"isConnected":true,"interfaces":{"multimeterInterface":{"state":"valid","power":2754950,"energy":4702936}},"statistics":{"powers":[{"interval":10,"statisticsState":"valid","period":"hour","values":[2754950]}],"energies":[{"interval":900,"period":"day","values":[817,233]},{"interval":2678400,"period":"twoYears","values":[188117,562746]}]}}`
	reducedUnit = `{"isConnected":true,"interfaces":{"multimeterInterface":{"state":"unknown"}},"statistics":{"powers":[{"interval":10,"statisticsState":"unknown","period":"hour","values":[0]}],"energies":[{"interval":900,"period":"day","values":[3000,0]},{"interval":86400,"period":"month","values":[8000,59000]},{"interval":2678400,"period":"twoYears","values":[477000,1159000,420000]}]}}`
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

// expire drops all sessions like a Fritzbox restart
func (fb *fritzbox) expire() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	clear(fb.valid)
}

func TestMeterReading(t *testing.T) {
	_, srv := newFritzbox(fullUnit)
	defer srv.Close()

	conn, err := NewConnection(srv.URL, testAIN, "user-full", "secret", 1)
	require.NoError(t, err)
	assert.Equal(t, testAIN+"-1", conn.UID)

	power, err := conn.CurrentPower()
	require.NoError(t, err)
	assert.Equal(t, 2754.95, power)

	// meter reading instead of the current month's energy
	energy, err := conn.TotalEnergy()
	require.NoError(t, err)
	assert.Equal(t, 4702.936, energy)
}

func TestReducedResolution(t *testing.T) {
	_, srv := newFritzbox(reducedUnit)
	defer srv.Close()

	conn, err := NewConnection(srv.URL, testAIN, "user-reduced", "secret", 1)
	require.NoError(t, err)

	power, err := conn.CurrentPower()
	require.NoError(t, err)
	assert.Equal(t, 0.0, power)

	// sum of the two years statistics
	energy, err := conn.TotalEnergy()
	require.NoError(t, err)
	assert.Equal(t, 2056.0, energy)
}

func TestRejectedSessionRelogin(t *testing.T) {
	fb, srv := newFritzbox(fullUnit)
	defer srv.Close()

	conn, err := NewConnection(srv.URL, testAIN, "user-reject", "secret", 1)
	require.NoError(t, err)
	assert.Equal(t, 1, fb.logins)

	fb.expire()
	conn.unitG.Reset()

	// rejected session id is dropped and the request repeated with a fresh login,
	// without renewing the dead session id
	_, err = conn.TotalEnergy()
	require.NoError(t, err)
	assert.Equal(t, 2, fb.logins)
	assert.Equal(t, 1, fb.rejects)
	assert.Equal(t, 0, fb.renews)
}

func TestSharedSession(t *testing.T) {
	fb, srv := newFritzbox(fullUnit)
	defer srv.Close()

	c1, err := NewConnection(srv.URL, testAIN, "user-shared", "secret", 1)
	require.NoError(t, err)
	c2, err := NewConnection(srv.URL, testAIN, "user-shared", "secret", 2)
	require.NoError(t, err)

	// both devices of the same box and user use a single login
	assert.Equal(t, 1, fb.logins)

	fb.expire()
	c1.unitG.Reset()
	c2.unitG.Reset()

	_, err = c1.TotalEnergy()
	require.NoError(t, err)
	_, err = c2.TotalEnergy()
	require.NoError(t, err)

	// the second connection picks up the new session without another login
	assert.Equal(t, 2, fb.logins)
	assert.Equal(t, 1, fb.rejects)
}
