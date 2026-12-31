package config_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zoikogroup/zoikotax/backend/internal/platform/config"
)

// required is the minimum a cell needs to start. Each test sets these and then
// varies one thing, so a failure names the thing that was varied.
var required = map[string]string{
	"ZTAX_CELL":             "local-dev",
	"ZTAX_REGION":           "local",
	"ZTAX_ENVIRONMENT":      "development",
	"ZTAX_TRAIN_APP":        "0.0.0-dev",
	"ZTAX_TRAIN_CONTENT":    "0.0.0-dev",
	"ZTAX_TRAIN_AI":         "0.0.0-dev",
	"ZTAX_TRAIN_ADAPTER":    "0.0.0-dev",
	"ZTAX_TRAIN_INFRA":      "0.0.0-dev",
	"ZTAX_TRAIN_SCHEMA":     "0.0.0-dev",
	"ZTAX_TRAIN_MIGRATION":  "0.0.0-dev",
	"ZTAX_DATABASE_URL_REF": "local://postgres",
	"ZTAX_SECURE_COOKIES":   "false",
}

// withEnv puts the process in a known environment, and that means *known*
// rather than merely populated: it unsets every ZTAX_ variable the case did not
// ask for, restoring them afterwards.
//
// That is not tidiness. config.Load refuses to start on an unrecognised ZTAX_
// variable (ADR-0017 §2.1), and a CI job legitimately exports variables this
// process does not recognise — ZTAX_TEST_DATABASE_URL and
// ZTAX_MIGRATE_DATABASE_URL belong to the migration runner and the integration
// tier, not to the cell. A test that read the ambient environment would pass on
// a laptop and fail in CI, which is one instance of exactly the divergence this
// package exists to prevent.
func withEnv(t *testing.T, overrides map[string]string) {
	t.Helper()

	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(name, config.Prefix) {
			continue
		}
		if _, asked := required[name]; asked {
			continue
		}
		if _, asked := overrides[name]; asked {
			continue
		}
		// name and value are declared inside the loop body, so each cleanup
		// closure captures its own pair.
		if err := os.Unsetenv(name); err != nil {
			t.Fatalf("unset %s: %v", name, err)
		}
		t.Cleanup(func() { _ = os.Setenv(name, value) })
	}

	for name, value := range required {
		t.Setenv(name, value)
	}
	for name, value := range overrides {
		t.Setenv(name, value)
	}
}

// TestContentIsConfiguredInPairs is the fail-closed rule in ADR-0005 §2.6: a
// cell never loads content it cannot verify.
//
// The half-configured cases are the point. A directory with no keyring would
// either run unverified content or refuse every bundle, and a keyring with no
// directory verifies nothing — both are worse than not starting, and both are
// the shape a partial rollout takes.
func TestContentIsConfiguredInPairs(t *testing.T) {
	for _, tc := range []struct {
		name     string
		dir      string
		keyring  string
		evidence string
		wantErr  bool
	}{
		{name: "neither, which is a cell with no content", wantErr: false},
		{name: "both, with an evidence store", dir: "/srv/content", keyring: "/srv/keyring.json", evidence: "/srv/evidence", wantErr: false},
		{name: "both, with nowhere to record a decision", dir: "/srv/content", keyring: "/srv/keyring.json", wantErr: true},
		{name: "an evidence store alone, which reads what was recorded", evidence: "/srv/evidence", wantErr: false},
		{name: "a directory with no keyring", dir: "/srv/content", evidence: "/srv/evidence", wantErr: true},
		{name: "a keyring with no directory", keyring: "/srv/keyring.json", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withEnv(t, map[string]string{
				"ZTAX_CONTENT_DIR":     tc.dir,
				"ZTAX_CONTENT_KEYRING": tc.keyring,
				"ZTAX_EVIDENCE_DIR":    tc.evidence,
			})

			cfg, err := config.Load()
			if tc.wantErr {
				if err == nil {
					t.Fatal("started; a cell must not be half-configured for content")
				}
				if !errors.Is(err, config.ErrInvalid) {
					t.Errorf("error %v is not ErrInvalid", err)
				}
				if !strings.Contains(err.Error(), "ZTAX_CONTENT_DIR") && !strings.Contains(err.Error(), "ZTAX_EVIDENCE_DIR") {
					t.Errorf("error %q does not name the variables at fault", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("did not start: %v", err)
			}
			if cfg.ContentDir != tc.dir || cfg.ContentKeyring != tc.keyring || cfg.EvidenceDir != tc.evidence {
				t.Errorf("read %q/%q, set %q/%q", cfg.ContentDir, cfg.ContentKeyring, tc.dir, tc.keyring)
			}
		})
	}
}

// TestUnknownVariablesRefuseToStart is ADR-0017 §2.1. It is tested here because
// adding ZTAX_CONTENT_DIR to the known table is exactly the kind of change that
// breaks it — a variable added to Config and forgotten in `known` fails this
// way round, and one added to `known` and forgotten in Config fails silently.
func TestUnknownVariablesRefuseToStart(t *testing.T) {
	withEnv(t, map[string]string{"ZTAX_CONTENT_DIRECTORY": "/srv/content"})

	_, err := config.Load()
	if err == nil {
		t.Fatal("started with an unrecognised ZTAX_ variable; a typo would silently take the default")
	}
	if !strings.Contains(err.Error(), "ZTAX_CONTENT_DIRECTORY") {
		t.Errorf("error %q does not name the variable", err)
	}
}

// TestTelemetryConfiguration covers ADR-0015's settings: tracing is off until a
// deployment names its collector, OTLP in clear is a development affordance,
// and a sample ratio outside [0, 1] refuses to start rather than being clamped.
func TestTelemetryConfiguration(t *testing.T) {
	t.Run("off by default", func(t *testing.T) {
		withEnv(t, nil)
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.OTLPEndpoint != "" || cfg.OTLPInsecure || cfg.TraceSampleRatio != 0.1 {
			t.Fatalf("defaults: endpoint %q insecure %v ratio %v", cfg.OTLPEndpoint, cfg.OTLPInsecure, cfg.TraceSampleRatio)
		}
	})
	t.Run("insecure outside development", func(t *testing.T) {
		withEnv(t, map[string]string{
			"ZTAX_ENVIRONMENT": "staging", "ZTAX_SECURE_COOKIES": "true", "ZTAX_OTLP_INSECURE": "true",
		})
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "ZTAX_OTLP_INSECURE") {
			t.Fatalf("started with OTLP in clear outside development: %v", err)
		}
	})
	for _, bad := range []string{"1.5", "-0.1", "half"} {
		t.Run("ratio "+bad, func(t *testing.T) {
			withEnv(t, map[string]string{"ZTAX_TRACE_SAMPLE_RATIO": bad})
			if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "ZTAX_TRACE_SAMPLE_RATIO") {
				t.Fatalf("accepted ratio %q: %v", bad, err)
			}
		})
	}
}

// TestBootstrapExtraRolesAreDevelopmentOnly: one person holding ADMIN and a
// fiscal role is what the route table separates, and a laptop is the only
// place it is tolerated.
func TestBootstrapExtraRolesAreDevelopmentOnly(t *testing.T) {
	t.Run("parsed in development", func(t *testing.T) {
		withEnv(t, map[string]string{"ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES": " ANALYST, AUDITOR ,"})
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(cfg.BootstrapAdminExtraRoles, "|") != "ANALYST|AUDITOR" {
			t.Fatalf("roles %q", cfg.BootstrapAdminExtraRoles)
		}
	})
	t.Run("refused outside development", func(t *testing.T) {
		withEnv(t, map[string]string{
			"ZTAX_ENVIRONMENT": "staging", "ZTAX_SECURE_COOKIES": "true", "ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES": "ANALYST",
		})
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES") {
			t.Fatalf("granted a fiscal role to ADMIN outside development: %v", err)
		}
	})
	for _, bad := range []string{"ADMIN", "analyst", "SUPERUSER"} {
		t.Run("role "+bad, func(t *testing.T) {
			withEnv(t, map[string]string{"ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES": bad})
			if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES") {
				t.Fatalf("accepted role %q: %v", bad, err)
			}
		})
	}
}

func TestMailIsConfiguredWhole(t *testing.T) {
	whole := map[string]string{
		"ZTAX_SMTP_ADDR":         "smtpout.secureserver.net:465",
		"ZTAX_SMTP_USERNAME":     "info@zoikotax.com",
		"ZTAX_SMTP_PASSWORD_REF": "local://smtp-password",
		"ZTAX_MAIL_FROM":         "ZoikoTax <info@zoikotax.com>",
		"ZTAX_CONTACT_TO":        "info@zoikotax.com",
		"ZTAX_PUBLIC_URL":        "http://localhost:8080",
	}
	with := func(name, value string) map[string]string {
		m := map[string]string{}
		for k, v := range whole {
			m[k] = v
		}
		m[name] = value
		return m
	}
	for _, tc := range []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{name: "none, which is a cell that sends no mail", env: map[string]string{}},
		{name: "all of it", env: whole},
		{name: "no port", env: with("ZTAX_SMTP_ADDR", "smtpout.secureserver.net"), wantErr: "ZTAX_SMTP_ADDR"},
		{name: "no password", env: with("ZTAX_SMTP_PASSWORD_REF", ""), wantErr: "ZTAX_SMTP_PASSWORD_REF"},
		{name: "no sender", env: with("ZTAX_MAIL_FROM", ""), wantErr: "ZTAX_MAIL_FROM"},
		{name: "a sender that is not an address", env: with("ZTAX_MAIL_FROM", "ZoikoTax"), wantErr: "ZTAX_MAIL_FROM"},
		{name: "no base for links", env: with("ZTAX_PUBLIC_URL", ""), wantErr: "ZTAX_PUBLIC_URL"},
		{name: "a base that is not a URL", env: with("ZTAX_PUBLIC_URL", "localhost:8080"), wantErr: "ZTAX_PUBLIC_URL"},
		{name: "an inbox that is not an address", env: with("ZTAX_CONTACT_TO", "info"), wantErr: "ZTAX_CONTACT_TO"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withEnv(t, tc.env)
			cfg, err := config.Load()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v; want one naming %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("did not start: %v", err)
			}
			if cfg.SMTPAddr != tc.env["ZTAX_SMTP_ADDR"] || cfg.PublicURL != tc.env["ZTAX_PUBLIC_URL"] {
				t.Errorf("read %q/%q", cfg.SMTPAddr, cfg.PublicURL)
			}
		})
	}
}

func TestEmailedLinksAreHTTPSOutsideDevelopment(t *testing.T) {
	withEnv(t, map[string]string{
		"ZTAX_ENVIRONMENT":    "staging",
		"ZTAX_SECURE_COOKIES": "true",
		"ZTAX_PUBLIC_URL":     "http://tax.example.com",
	})
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "ZTAX_PUBLIC_URL") {
		t.Fatalf("error %v; want plain-HTTP links refused outside development", err)
	}
}

// The approved-ontology list is optional: unset means no check, and the
// variable is a recognised ZTAX_ name rather than a refused typo.
func TestTheApprovedOntologyListIsOptional(t *testing.T) {
	withEnv(t, nil)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OntologyApprovedList != "" {
		t.Fatalf("OntologyApprovedList = %q, want empty by default", cfg.OntologyApprovedList)
	}
	withEnv(t, map[string]string{"ZTAX_ONTOLOGY_APPROVED_LIST": "/srv/approved.json"})
	cfg, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OntologyApprovedList != "/srv/approved.json" {
		t.Fatalf("OntologyApprovedList = %q", cfg.OntologyApprovedList)
	}
}

// The Gateway deadline default is 5s. The screen's request limit must stay above
// it and the "still waiting" line below it (frontend/tests/intelligence.test.mjs
// reads this default). Change it only after measuring the model.
func TestTheGatewayDeadlineDefaultIsFiveSeconds(t *testing.T) {
	withEnv(t, nil)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AIGatewayDeadline != 5*time.Second {
		t.Fatalf("AIGatewayDeadline = %s, want 5s", cfg.AIGatewayDeadline)
	}
}

// A valid override is read as given; the default is not touched.
func TestTheGatewayDeadlineCanBeOverriddenFromTheEnvironment(t *testing.T) {
	for raw, want := range map[string]time.Duration{
		"8s":     8 * time.Second,
		"1500ms": 1500 * time.Millisecond,
		"1m":     time.Minute,
	} {
		withEnv(t, map[string]string{"ZTAX_AI_GATEWAY_DEADLINE": raw})
		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if cfg.AIGatewayDeadline != want {
			t.Fatalf("%q: AIGatewayDeadline = %s, want %s", raw, cfg.AIGatewayDeadline, want)
		}
	}
}

// A deadline that is not a positive duration stops the process at start, and the
// message names the variable, so nobody finds out from a request that hangs or
// fails at once.
func TestAnInvalidGatewayDeadlineRefusesToStart(t *testing.T) {
	for _, raw := range []string{"0", "0s", "-5s", "five", "5", " ", "5 seconds", "1e3s"} {
		withEnv(t, map[string]string{"ZTAX_AI_GATEWAY_DEADLINE": raw})
		_, err := config.Load()
		if err == nil {
			t.Fatalf("%q: started with an invalid deadline", raw)
		}
		if !strings.Contains(err.Error(), "ZTAX_AI_GATEWAY_DEADLINE") {
			t.Fatalf("%q: the error does not name the variable: %v", raw, err)
		}
	}
}

// Reading the official websites takes its own switch, and on a hosted server, which
// also runs as development, a second one.
func TestReadingOfficialWebsitesIsOffAndNeedsItsOwnSwitchOnAHostedServer(t *testing.T) {
	whole := func(change map[string]string) map[string]string {
		env := map[string]string{"ZTAX_ENVIRONMENT": "development", "ZTAX_WATCH_LIST": "/list.json", "ZTAX_WATCH_AUTO": "true",
			"ZTAX_WATCH_AUTO_OFFICIAL": "true", "ZTAX_WATCH_AUTO_TENANTS": "real-watch", "ZTAX_PUBLIC_URL": "http://localhost:23000"}
		for k, v := range change {
			env[k] = v
		}
		return env
	}
	withEnv(t, map[string]string{"ZTAX_ENVIRONMENT": "development", "ZTAX_WATCH_LIST": "/list.json"})
	if c, err := config.Load(); err != nil || c.WatchAuto || c.WatchAutoOfficial {
		t.Fatalf("development, by default: %v, %v, %v", c.WatchAuto, c.WatchAutoOfficial, err)
	}
	withEnv(t, map[string]string{"ZTAX_ENVIRONMENT": "development", "ZTAX_WATCH_LIST": "/list.json", "ZTAX_WATCH_AUTO": "true",
		"ZTAX_WATCH_AUTO_SITE": "http://localhost:8090", "ZTAX_WATCH_AUTO_TENANTS": "a"})
	if c, err := config.Load(); err != nil || c.WatchAutoOfficial {
		t.Fatalf("with the test website: %v, %v", c.WatchAutoOfficial, err)
	}
	withEnv(t, whole(nil))
	if c, err := config.Load(); err != nil || !c.WatchAuto || !c.WatchAutoOfficial || c.WatchAutoTrialEvery != 0 {
		t.Fatalf("whole: %+v, %v", c, err)
	}
	for name, change := range map[string]map[string]string{
		"production": {"ZTAX_ENVIRONMENT": "production", "ZTAX_PUBLIC_URL": "https://localhost"}, "without the watch": {"ZTAX_WATCH_AUTO": "false"},
		"the fast trial": {"ZTAX_WATCH_AUTO_TRIAL_EVERY": "1h"}, "with the test website": {"ZTAX_WATCH_AUTO_SITE": "http://localhost:8090"},
		"the VM": {"ZTAX_PUBLIC_URL": "https://app.zoikotax.com"}, "a name that looks local": {"ZTAX_PUBLIC_URL": "http://localhost.example.com"},
		"no address": {"ZTAX_PUBLIC_URL": ""}, "no list": {"ZTAX_WATCH_LIST": ""}, "no tenant": {"ZTAX_WATCH_AUTO_TENANTS": ""},
		"not a yes or no": {"ZTAX_WATCH_AUTO_OFFICIAL": "1"},
	} {
		withEnv(t, whole(change))
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "ZTAX_WATCH_AUTO") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// ZTAX_WATCH_AUTO_OFFICIAL_HOSTED allows the hosted server and lifts nothing else:
// a laptop starts with it or without it, and every other refusal stays.
func TestTheHostedSwitchAllowsAHostedServerAndNothingElse(t *testing.T) {
	const vm = "https://app.zoikotax.com"
	load := func(change map[string]string) (config.Config, error) {
		env := map[string]string{"ZTAX_ENVIRONMENT": "development", "ZTAX_WATCH_LIST": "/list.json", "ZTAX_WATCH_AUTO": "true",
			"ZTAX_WATCH_AUTO_OFFICIAL": "true", "ZTAX_WATCH_AUTO_OFFICIAL_HOSTED": "true", "ZTAX_WATCH_AUTO_TENANTS": "real-watch",
			"ZTAX_PUBLIC_URL": vm}
		for k, v := range change {
			env[k] = v
		}
		withEnv(t, env)
		return config.Load()
	}
	// The values docker-compose.yml passes when .env says nothing.
	if c, err := load(map[string]string{"ZTAX_WATCH_AUTO": "false", "ZTAX_WATCH_AUTO_OFFICIAL": "false",
		"ZTAX_WATCH_AUTO_OFFICIAL_HOSTED": "false", "ZTAX_WATCH_AUTO_TENANTS": ""}); err != nil || c.WatchAuto || c.WatchAutoOfficial || c.WatchAutoOfficialHosted {
		t.Errorf("a hosted server by default: %v, %v, %v, %v", c.WatchAuto, c.WatchAutoOfficial, c.WatchAutoOfficialHosted, err)
	}
	for _, address := range []string{vm, "http://localhost:23000"} {
		if c, err := load(map[string]string{"ZTAX_PUBLIC_URL": address}); err != nil || !c.WatchAutoOfficial || c.WatchAutoTrialEvery != 0 {
			t.Errorf("%s: %v, %v", address, c.WatchAutoOfficial, err)
		}
	}
	for name, change := range map[string]map[string]string{
		"switched off": {"ZTAX_WATCH_AUTO_OFFICIAL_HOSTED": "false"}, "left out": {"ZTAX_WATCH_AUTO_OFFICIAL_HOSTED": ""},
		"not a yes or no": {"ZTAX_WATCH_AUTO_OFFICIAL_HOSTED": "1"}, "on its own": {"ZTAX_WATCH_AUTO_OFFICIAL": "false"},
		"without the watch": {"ZTAX_WATCH_AUTO": "false"}, "no tenant": {"ZTAX_WATCH_AUTO_TENANTS": ""}, "no list": {"ZTAX_WATCH_LIST": ""},
		"the fast trial": {"ZTAX_WATCH_AUTO_TRIAL_EVERY": "1h"}, "with the test website": {"ZTAX_WATCH_AUTO_SITE": "http://localhost:8090"},
		"production": {"ZTAX_ENVIRONMENT": "production"}, "staging": {"ZTAX_ENVIRONMENT": "staging"},
	} {
		if _, err := load(change); err == nil || !strings.Contains(err.Error(), "ZTAX_WATCH_AUTO") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The automatic source watch is off unless asked for, only runs in development,
// and does not start half configured.
func TestTheAutomaticSourceWatchIsOffAndDevelopmentOnly(t *testing.T) {
	whole := func(change map[string]string) map[string]string {
		env := map[string]string{"ZTAX_ENVIRONMENT": "development", "ZTAX_WATCH_LIST": "/list.json", "ZTAX_WATCH_AUTO": "true",
			"ZTAX_WATCH_AUTO_SITE": "http://localhost:8090", "ZTAX_WATCH_AUTO_TENANTS": "a, b,", "ZTAX_WATCH_AUTO_TRIAL_EVERY": "3m"}
		for k, v := range change {
			env[k] = v
		}
		return env
	}
	withEnv(t, nil)
	if c, err := config.Load(); err != nil || c.WatchAuto {
		t.Fatalf("by default: on = %v, %v", c.WatchAuto, err)
	}
	withEnv(t, whole(nil))
	c, err := config.Load()
	if err != nil || !c.WatchAuto || len(c.WatchAutoTenants) != 2 || c.WatchAutoInterval != time.Minute || c.WatchAutoTrialEvery != 3*time.Minute {
		t.Fatalf("whole: %+v, %v", c, err)
	}
	for name, change := range map[string]map[string]string{
		"production": {"ZTAX_ENVIRONMENT": "production"}, "staging": {"ZTAX_ENVIRONMENT": "staging"}, "no list": {"ZTAX_WATCH_LIST": ""},
		"no site": {"ZTAX_WATCH_AUTO_SITE": ""}, "no tenant": {"ZTAX_WATCH_AUTO_TENANTS": " , "}, "a trial too fast": {"ZTAX_WATCH_AUTO_TRIAL_EVERY": "5s"},
		"no duration": {"ZTAX_WATCH_AUTO_TRIAL_EVERY": "often"}, "not a yes or no": {"ZTAX_WATCH_AUTO": "yes"},
	} {
		withEnv(t, whole(change))
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "ZTAX_WATCH_AUTO") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
