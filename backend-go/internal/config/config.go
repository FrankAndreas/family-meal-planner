// Package config reads the backend's settings from the environment, once at the start (backend/app/config.py and the
// places that read the environment of their own: database.py, ai.py, bring.py, inbox_api.py, main.py, hub.py).
package config

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the family's time zone, also where the system has none

	"github.com/frankandreas/family-meal-planner/backend-go/internal/pytext"
)

// Defaults of the settings that have one.
const (
	DefaultDatabaseURL    = "sqlite:///./data/meals.db"
	DefaultTZ             = "Europe/Zurich"
	DefaultAIModel        = "google/gemma-4-31B-it"
	DefaultAICallsPerHour = 30
	defaultHubURL         = "http://localhost:8086"
	defaultHubAppKey      = "meals"
	defaultDataDir        = "./data"
	defaultLanguageValue  = "de"
)

// Settings are the backend's settings. An empty string or list: not set.
type Settings struct {
	DatabaseURL string
	// DataDir is where the files live (the database too, when DATABASE_URL does not say).
	DataDir string
	// Location is the family's time zone (TZ).
	Location *time.Location
	// DefaultLanguage ("de" or "en") is the language of people who haven't picked one.
	DefaultLanguage string
	// CORSOrigins are the origins the browser tests' frontend runs on; none in Docker, where nginx serves both.
	CORSOrigins []string
	// InboundSecret is the secret of the mail worker; empty: recipe mails are off.
	InboundSecret string
	// AIToken, AIProductID, AIModel and AICallsPerHour are the Infomaniak AI's (ai.Settings).
	AIToken        string
	AIProductID    string
	AIModel        string
	AICallsPerHour int
	// AIFake and BringFake are for browser tests (AI_FAKE=1, BRING_FAKE=1): fixed answers instead of the services.
	AIFake    bool
	BringFake bool
	// HubURL is the family hub as the backend reaches it, HubPublicURL as the browser does (logins), HubAppKey is this
	// app's key there. All without a trailing "/".
	HubURL       string
	HubPublicURL string
	HubAppKey    string
}

// env is config.env of Python: the variable, or def when it is unset or empty, stripped of Python's whitespace.
func env(getenv func(string) string, name, def string) string {
	v := getenv(name)
	if v == "" {
		v = def
	}
	return pytext.Strip(v)
}

// FromEnv reads the settings through getenv (os.Getenv). The error names the variable that stops the start: only TZ.
func FromEnv(getenv func(string) string) (Settings, error) {
	zone := env(getenv, "TZ", DefaultTZ)
	location, err := loadLocation(zone)
	if err != nil {
		return Settings{}, fmt.Errorf("TZ %q is no time zone: %w", zone, err)
	}
	s := Settings{
		DatabaseURL:     DatabaseURL(getenv),
		DataDir:         env(getenv, "DATA_DIR", defaultDataDir),
		Location:        location,
		DefaultLanguage: defaultLanguageValue,
		InboundSecret:   env(getenv, "INBOUND_SECRET", ""),
		AIToken:         env(getenv, "INFOMANIAK_AI_TOKEN", ""),
		AIProductID:     env(getenv, "INFOMANIAK_AI_PRODUCT_ID", ""),
		AIModel:         env(getenv, "AI_MODEL", DefaultAIModel),
		AICallsPerHour:  callsPerHour(env(getenv, "AI_CALLS_PER_HOUR", "")),
		AIFake:          env(getenv, "AI_FAKE", "") == "1",
		BringFake:       env(getenv, "BRING_FAKE", "") == "1",
	}
	if strings.ToLower(env(getenv, "DEFAULT_LANGUAGE", defaultLanguageValue)) == "en" {
		s.DefaultLanguage = "en"
	}
	// main.py: allow_origins=config.env("CORS_ORIGINS").split(","): the entries are not trimmed
	if origins := env(getenv, "CORS_ORIGINS", ""); origins != "" {
		s.CORSOrigins = strings.Split(origins, ",")
	}
	// The hub client's (family_hub_client): `os.getenv(name) or default`, then rstrip("/"), nothing stripped
	s.HubURL = strings.TrimRight(orDefault(getenv("HUB_URL"), defaultHubURL), "/")
	s.HubPublicURL = strings.TrimRight(orDefault(getenv("HUB_PUBLIC_URL"), s.HubURL), "/")
	s.HubAppKey = orDefault(getenv("HUB_APP_KEY"), defaultHubAppKey)
	return s, nil
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// DatabaseURL is DATABASE_URL with its default (database.py). The commands for a backup need only this one, and work
// whatever is wrong with the other settings. Python takes the variable as it is; a value that is only blank is
// the default here, as empty is (an empty URL stops Python's start).
func DatabaseURL(getenv func(string) string) string {
	if v := pytext.Strip(getenv("DATABASE_URL")); v != "" {
		return getenv("DATABASE_URL")
	}
	return DefaultDatabaseURL
}

// loadLocation is zoneinfo.ZoneInfo(name): a name of the time zone database. Go also reads "Local" and "" as zones.
func loadLocation(name string) (*time.Location, error) {
	if name == "" || strings.EqualFold(name, "Local") {
		return nil, fmt.Errorf("unknown time zone %s", name)
	}
	return time.LoadLocation(name)
}

// callsPerHour is ai.Settings.from_env's `int(AI_CALLS_PER_HOUR or 30)`: a value that is no integer is the default.
func callsPerHour(value string) int {
	if value == "" {
		return DefaultAICallsPerHour
	}
	n, ok := pyInt(value)
	if !ok {
		return DefaultAICallsPerHour
	}
	return n
}

// pyInt is Python's int(text) of a stripped text: an optional sign and ASCII digits, which may be grouped by single
// underscores. (Python reads other scripts' digits too: not here.) A number beyond int range is clamped.
func pyInt(s string) (int, bool) {
	digits := strings.TrimLeft(s, "+-")
	if len(s)-len(digits) > 1 || digits == "" || strings.HasPrefix(digits, "_") || strings.HasSuffix(digits, "_") ||
		strings.Contains(digits, "__") {
		return 0, false
	}
	for _, r := range digits {
		if r != '_' && (r < '0' || r > '9') {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s[:len(s)-len(digits)]+strings.ReplaceAll(digits, "_", ""), 10, 64)
	if err != nil {
		if s[0] == '-' {
			return -int(^uint(0)>>1) - 1, true
		}
		return int(^uint(0) >> 1), true
	}
	return int(n), true
}

// AIEnabled is ai.Settings.enabled: token, product ID and a positive number of calls.
func (s Settings) AIEnabled() bool {
	return s.AIToken != "" && s.AIProductID != "" && s.AICallsPerHour > 0
}

// LogSummary logs what is switched on, at the start: main.start's three lines. Never a secret.
func (s Settings) LogSummary() {
	slog.Info("Recipe mails: " + onOff(s.InboundSecret != "", "configured", "not configured (INBOUND_SECRET empty)"))
	slog.Info(fmt.Sprintf("Family hub: %s (logins at %s, app key %s)", s.HubURL, s.HubPublicURL, s.HubAppKey))
	slog.Info("AI: " + onOff(s.AIEnabled(), "configured", "not configured (no token, product ID or calls)"))
}

func onOff(on bool, yes, no string) string {
	if on {
		return yes
	}
	return no
}
