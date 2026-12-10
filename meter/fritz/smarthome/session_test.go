package smarthome

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// expire drops all sessions like a Fritzbox restart
func (fb *fritzbox) expire() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	clear(fb.valid)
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
