package smarthome

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/meter/fritz"
	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/request"
	"github.com/evcc-io/evcc/util/transport"
)

// FRITZ! Smarthome REST API (FritzOS 8.2+)
// https://fritz.support/resources/SmarthomeRestApiFRITZOS82.html

// Connection implements the new REST API for Fritz smarthome devices
type Connection struct {
	*request.Helper
	*fritz.Settings
	UID   string // unitUid resolved from /devices
	unitG util.Cacheable[Unit]
}

// NewConnection creates a new REST API connection
func NewConnection(uri, ain, user, password string, unit int) (*Connection, error) {
	if uri == "" {
		uri = "https://fritz.box"
	}

	if ain == "" {
		return nil, errors.New("missing ain")
	}

	settings := &fritz.Settings{
		URI:      strings.TrimRight(uri, "/"),
		AIN:      ain,
		User:     user,
		Password: password,
		Unit:     unit,
	}

	log := util.NewLogger("fritzsmarthome").Redact(password)

	conn := &Connection{
		Helper:   request.NewHelper(log),
		Settings: settings,
	}

	conn.Client.Transport = request.NewTripper(log, transport.Insecure())

	uid, err := conn.resolveUnitUID(unit)
	if err != nil {
		return nil, err
	}
	conn.UID = uid

	// cache unit data for 2 seconds to avoid excessive API calls
	conn.unitG = util.ResettableCached(func() (Unit, error) {
		return conn.getUnit()
	}, 2*time.Second)

	return conn, nil
}

// resolveUnitUID looks up the device by AIN and returns its unitUid at the given index
func (c *Connection) resolveUnitUID(unit int) (string, error) {
	uri := fmt.Sprintf("%s/api/v0/smarthome/overview/devices", c.URI)

	var devices []Device
	if err := c.doJSON("GET", uri, nil, &devices); err != nil {
		return "", err
	}

	for _, d := range devices {
		if d.AIN != c.AIN {
			continue
		}
		if len(d.UnitUids) < unit {
			return "", fmt.Errorf("invalid unit %d, got %v", unit, d.UnitUids)
		}
		return d.UnitUids[unit-1], nil
	}

	return "", fmt.Errorf("ain not found: %s", c.AIN)
}

// doJSON executes an authorized REST API request. If the Fritzbox rejects the
// session id, it is dropped and the request repeated once with a fresh login.
func (c *Connection) doJSON(method, uri string, data any, res any) error {
	for attempt := 0; ; attempt++ {
		sid, err := c.GetSessionID(c.Helper)
		if err != nil {
			return err
		}

		headers := map[string]string{"Authorization": "AVM-SID " + sid}

		var req *http.Request
		if data != nil {
			req, _ = request.New(method, uri, request.MarshalJSON(data), headers, request.JSONEncoding)
		} else {
			req, _ = request.New(method, uri, nil, headers, request.AcceptJSON)
		}

		err = c.DoJSON(req, res)

		var se *request.StatusError
		if attempt == 0 && errors.As(err, &se) && se.HasStatus(http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden) {
			c.InvalidateSessionID(sid)
			continue
		}

		return err
	}
}

// getUnit fetches unit data from REST API
func (c *Connection) getUnit() (Unit, error) {
	uri := fmt.Sprintf("%s/api/v0/smarthome/overview/units/%s", c.URI, url.PathEscape(c.UID))

	var unit Unit
	if err := c.doJSON("GET", uri, nil, &unit); err != nil {
		return Unit{}, err
	}

	if !unit.IsConnected {
		return unit, api.ErrNotAvailable
	}

	return unit, nil
}

// CurrentPower implements the api.Meter interface
func (c *Connection) CurrentPower() (float64, error) {
	unit, err := c.unitG.Get()
	if err != nil {
		return 0, err
	}

	if mm := unit.multimeter(); mm != nil {
		return mm.Power / 1000, nil // mW ==> W
	}

	if unit.Statistics != nil && len(unit.Statistics.Powers) > 0 {
		if stats := unit.Statistics.Powers[0].Values; len(stats) > 0 {
			return (float64)(stats[0]) / 1000, nil
		}
	}

	return 0, api.ErrNotAvailable
}

var _ api.MeterEnergy = (*Connection)(nil)

// TotalEnergy implements the api.MeterEnergy interface
func (c *Connection) TotalEnergy() (float64, error) {
	unit, err := c.unitG.Get()
	if err != nil {
		return 0, err
	}

	// meter reading, only available if the smart meter provides full resolution
	if mm := unit.multimeter(); mm != nil {
		return mm.Energy / 1000, nil // Wh ==> kWh
	}

	// Without the meter reading, sum up the longest statistics. Its oldest value
	// drops out when the period is full, which metrics handle as counter reset.
	// Using a single statistics value instead would fall back to zero with every
	// new period and could not serve as a counter.
	if e := unit.longestEnergies(); e != nil && len(e.Values) > 0 {
		var sum int64
		for _, v := range e.Values {
			sum += v
		}
		return float64(sum) / 1000, nil // Wh ==> kWh
	}

	return 0, api.ErrNotAvailable
}

// Temperature returns the temperature in °C
func (c *Connection) Temperature() (float64, error) {
	unit, err := c.unitG.Get()
	if err != nil {
		return 0, err
	}

	if unit.Interfaces == nil || unit.Interfaces.TemperatureInterface == nil {
		return 0, api.ErrNotAvailable
	}

	return unit.Interfaces.TemperatureInterface.Celsius, nil
}

// SwitchPresent checks if the device is connected
func (c *Connection) SwitchPresent() (bool, error) {
	unit, err := c.unitG.Get()
	if err != nil {
		if errors.Is(err, api.ErrNotAvailable) {
			return false, nil
		}
		return false, err
	}
	return unit.IsConnected, nil
}

// SwitchState returns the current switch state
func (c *Connection) SwitchState() (bool, error) {
	unit, err := c.unitG.Get()
	if err != nil {
		return false, err
	}

	if unit.Interfaces.OnOffInterface == nil {
		return false, errors.New("device has no switch")
	}

	return unit.Interfaces.OnOffInterface.State == "on", nil
}

// SwitchOn turns the switch on
func (c *Connection) SwitchOn() error {
	return c.setSwitch(true)
}

// SwitchOff turns the switch off
func (c *Connection) SwitchOff() error {
	return c.setSwitch(false)
}

// setSwitch sets the switch state via REST API
func (c *Connection) setSwitch(on bool) error {
	state := "off"
	if on {
		state = "on"
	}

	uri := fmt.Sprintf("%s/api/v0/smarthome/overview/units/%s", c.URI, url.PathEscape(c.UID))

	data := map[string]any{
		"onOffInterface": map[string]string{
			"state": state,
		},
	}

	var unit Unit
	if err := c.doJSON("PUT", uri, data, &unit); err != nil {
		return err
	}

	// Reset cache after state change
	c.unitG.Reset()

	// Verify state was changed
	if unit.Interfaces.OnOffInterface != nil {
		actualState := unit.Interfaces.OnOffInterface.State == "on"
		if actualState != on {
			return errors.New("switch state change failed")
		}
	}

	return nil
}
