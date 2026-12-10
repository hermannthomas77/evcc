package smarthome

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const reducedUnit = `{"isConnected":true,"interfaces":{"multimeterInterface":{"state":"unknown"}},"statistics":{"powers":[{"interval":10,"statisticsState":"unknown","period":"hour","values":[0]}],"energies":[{"interval":900,"period":"day","values":[3000,0]},{"interval":86400,"period":"month","values":[8000,59000]},{"interval":2678400,"period":"twoYears","values":[477000,1159000,420000]}]}}`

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
