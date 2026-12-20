package config_test

import (
	"bytes"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/config"
)

// from reads the settings from these variables only.
func from(t *testing.T, env map[string]string) config.Settings {
	t.Helper()
	found, err := config.FromEnv(func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Compose sets every variable, most of them empty: empty means the default, as unset does.
func TestEmptySettingsAreTheDefaults(t *testing.T) {
	for _, env := range []map[string]string{nil, {"TZ": "", "DATA_DIR": "", "DEFAULT_LANGUAGE": "", "AI_MODEL": "", "AI_CALLS_PER_HOUR": "", "DATABASE_URL": "", "CORS_ORIGINS": ""}} {
		s := from(t, env)
		if s.DatabaseURL != "sqlite:///./data/meals.db" || s.DataDir != "./data" || s.DefaultLanguage != "de" ||
			s.Location.String() != "Europe/Zurich" || s.AIModel != "google/gemma-4-31B-it" || s.AICallsPerHour != 30 ||
			s.CORSOrigins != nil || s.InboundSecret != "" || s.AIFake || s.BringFake || s.AIEnabled() {
			t.Errorf("settings = %+v", s)
		}
		if s.HubURL != "http://localhost:8086" || s.HubPublicURL != "http://localhost:8086" || s.HubAppKey != "meals" {
			t.Errorf("hub = %q, %q, %q", s.HubURL, s.HubPublicURL, s.HubAppKey)
		}
	}
}

func TestSettingsFromTheEnvironment(t *testing.T) {
	s := from(t, map[string]string{
		"DATABASE_URL":             "sqlite:////data/m.db",
		"DATA_DIR":                 " /srv/data ",
		"TZ":                       "UTC",
		"DEFAULT_LANGUAGE":         " EN ",
		"CORS_ORIGINS":             "http://a.example, http://b.example",
		"INBOUND_SECRET":           " s3 ",
		"INFOMANIAK_AI_TOKEN":      "tok",
		"INFOMANIAK_AI_PRODUCT_ID": "42",
		"AI_MODEL":                 "m",
		"AI_CALLS_PER_HOUR":        " 1_0 ",
		"AI_FAKE":                  "1",
		"BRING_FAKE":               "1",
		"HUB_URL":                  "http://hub:8000/",
		"HUB_PUBLIC_URL":           "https://home.example.ch//",
		"HUB_APP_KEY":              "mp",
	})
	// The origins are not trimmed, as in Python
	want := config.Settings{
		DatabaseURL: "sqlite:////data/m.db", DataDir: "/srv/data", Location: s.Location, DefaultLanguage: "en",
		CORSOrigins: []string{"http://a.example", " http://b.example"}, InboundSecret: "s3",
		AIToken: "tok", AIProductID: "42", AIModel: "m", AICallsPerHour: 10, AIFake: true, BringFake: true,
		HubURL: "http://hub:8000", HubPublicURL: "https://home.example.ch", HubAppKey: "mp",
	}
	if !reflect.DeepEqual(s, want) || s.Location.String() != "UTC" || !s.AIEnabled() {
		t.Errorf("settings = %+v\nwant       %+v", s, want)
	}
	// Anything but "en" is German; AI_FAKE is on for "1" only
	if s := from(t, map[string]string{"DEFAULT_LANGUAGE": "fr", "AI_FAKE": "true"}); s.DefaultLanguage != "de" || s.AIFake {
		t.Errorf("DEFAULT_LANGUAGE=fr, AI_FAKE=true: %q, %v", s.DefaultLanguage, s.AIFake)
	}
}

func TestABadTimeZoneIsAnError(t *testing.T) {
	for _, zone := range []string{"Nowhere/Land", "Local", " ", "../etc/passwd"} {
		_, err := config.FromEnv(func(name string) string {
			if name == "TZ" {
				return zone
			}
			return ""
		})
		if err == nil {
			t.Errorf("TZ=%q was accepted", zone)
		}
	}
}

// ai.Settings.from_env: a number of calls that is no integer is the default; zero or less switches the AI off.
func TestAICallsPerHour(t *testing.T) {
	for value, want := range map[string]int{
		"": 30, "abc": 30, "1.5": 30, "5": 5, "+7": 7, "-3": -3, "0": 0, "1__0": 30, "_1": 30, "1_": 30, "--1": 30,
		"99999999999999999999": int(^uint(0) >> 1),
	} {
		if got := from(t, map[string]string{"AI_CALLS_PER_HOUR": value}).AICallsPerHour; got != want {
			t.Errorf("AI_CALLS_PER_HOUR=%q: %d, want %d", value, got, want)
		}
	}
	off := from(t, map[string]string{"INFOMANIAK_AI_TOKEN": "t", "INFOMANIAK_AI_PRODUCT_ID": "p", "AI_CALLS_PER_HOUR": "0"})
	if off.AIEnabled() {
		t.Error("the AI is on with no calls")
	}
}

func TestDatabaseURLAloneForTheCommands(t *testing.T) {
	get := func(name string) string {
		return map[string]string{"DATABASE_URL": "sqlite:////x/y.db", "TZ": "Nowhere"}[name]
	}
	if got := config.DatabaseURL(get); got != "sqlite:////x/y.db" {
		t.Errorf("DatabaseURL = %q", got)
	}
}

func TestLogSummary(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)

	from(t, nil).LogSummary()
	text := buf.String()
	for _, want := range []string{
		`msg="Recipe mails: not configured (INBOUND_SECRET empty)"`,
		`msg="Family hub: http://localhost:8086 (logins at http://localhost:8086, app key meals)"`,
		`msg="AI: not configured (no token, product ID or calls)"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the summary lacks %s:\n%s", want, text)
		}
	}
	buf.Reset()
	from(t, map[string]string{"INBOUND_SECRET": "geheim", "INFOMANIAK_AI_TOKEN": "tokensecret", "INFOMANIAK_AI_PRODUCT_ID": "7"}).LogSummary()
	text = buf.String()
	if !strings.Contains(text, `msg="Recipe mails: configured"`) || !strings.Contains(text, `msg="AI: configured"`) {
		t.Errorf("the summary is wrong:\n%s", text)
	}
	if strings.Contains(text, "geheim") || strings.Contains(text, "tokensecret") {
		t.Errorf("the summary has a secret:\n%s", text)
	}
}
