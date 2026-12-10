package fritz

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/evcc-io/evcc/util/request"
	"golang.org/x/text/encoding/unicode"
)

// https://fritz.com/fileadmin/user_upload/Global/Service/Schnittstellen/AVM_Technical_Note_-_Session_ID_english_2021-05-03.pdf
const SessionTimeout = 15 * time.Minute

// FritzDECT settings
type Settings struct {
	URI, AIN, User, Password string
	Firmware82               bool // use new REST API (FritzOS 8.2+)
	Unit                     int  // unit index for multi-unit devices (REST API only)

	session *session
}

// session is shared by all connections to the same box and user. A Fritzbox
// that sees an invalid session id ends all sessions of the client ip, so
// separate sessions per device would invalidate each other.
type session struct {
	mu      sync.Mutex
	sid     string
	updated time.Time
}

var (
	sessionsMu sync.Mutex
	sessions   = make(map[string]*session)
)

func (s *Settings) shared() *session {
	sessionsMu.Lock()
	defer sessionsMu.Unlock()

	if s.session == nil {
		key := s.URI + "\x00" + s.User + "\x00" + s.Password
		if sessions[key] == nil {
			sessions[key] = new(session)
		}
		s.session = sessions[key]
	}

	return s.session
}

// InvalidateSessionID drops a session id the Fritzbox has rejected, so the
// next GetSessionID performs a fresh login instead of renewing the dead id
func (s *Settings) InvalidateSessionID(sid string) {
	ss := s.shared()
	ss.mu.Lock()
	defer ss.mu.Unlock()

	if ss.sid == sid {
		ss.sid = ""
		ss.updated = time.Time{}
	}
}

// Fritzbox helpers (credits to https://github.com/rsdk/ahago)

// GetSessionID returns a valid Fritzbox session ID, refreshing it when the
// previously fetched session has timed out.
func (s *Settings) GetSessionID(c *request.Helper) (string, error) {
	ss := s.shared()
	ss.mu.Lock()
	defer ss.mu.Unlock()

	if ss.sid != "" && time.Since(ss.updated) < SessionTimeout {
		return ss.sid, nil
	}

	uri := fmt.Sprintf("%s/login_sid.lua", s.URI)

	// try to renew the still-known session id instead of always performing a
	// fresh credentialed login (which triggers a Fritzbox login notification)
	if ss.sid != "" {
		if sid, err := renewSessionID(c, uri, ss.sid); err == nil {
			ss.sid = sid
			ss.updated = time.Now()
			return sid, nil
		}
	}

	body, err := c.GetBody(uri)
	if err != nil {
		return "", err
	}

	var v struct {
		SID       string
		Challenge string
	}

	if err = xml.Unmarshal(body, &v); err == nil && v.SID == "0000000000000000" {
		var challresp string
		if challresp, err = s.createChallengeResponse(v.Challenge); err == nil {
			params := url.Values{
				"username": {s.User},
				"response": {challresp},
			}

			if body, err = c.GetBody(uri + "?" + params.Encode()); err == nil {
				if err = xml.Unmarshal(body, &v); err == nil && v.SID == "0000000000000000" {
					return "", errors.New("invalid user or password")
				}
			}
		}
	}

	if err != nil {
		return "", err
	}

	ss.sid = v.SID
	ss.updated = time.Now()
	return v.SID, nil
}

// renewSessionID checks if the current session id is still valid and, if so,
// refreshes its timeout without requiring a new credentialed login
func renewSessionID(c *request.Helper, uri, sid string) (string, error) {
	body, err := c.GetBody(uri + "?" + url.Values{"sid": {sid}}.Encode())
	if err != nil {
		return "", err
	}

	var v struct{ SID string }
	if err := xml.Unmarshal(body, &v); err != nil {
		return "", err
	}

	if v.SID == "" || v.SID == "0000000000000000" {
		return "", errors.New("session expired")
	}

	return v.SID, nil
}

// createChallengeResponse creates the Fritzbox challenge response string
func (s *Settings) createChallengeResponse(challenge string) (string, error) {
	encoder := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder()
	utf16le, err := encoder.String(challenge + "-" + s.Password)
	if err != nil {
		return "", err
	}

	hash := md5.Sum([]byte(utf16le))
	md5hash := hex.EncodeToString(hash[:])

	return challenge + "-" + md5hash, nil
}
