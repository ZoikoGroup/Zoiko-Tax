// Package config loads process configuration from the environment, once, at boot.
//
// It implements ADR-0017. Configuration is environment variables only; there is
// no file, no config service and no runtime reload. A missing required value, an
// unparseable value, or an unrecognised ZTAX_ variable refuses to start — the
// last of those because a typo in a variable name would otherwise silently take
// a default.
//
// Configuration is not content. Nothing that changes a fiscal outcome belongs
// here; that lives in signed content bundles on the CONTENT train.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Prefix scopes every variable this process recognises.
const Prefix = "ZTAX_"

// Config is the immutable effective configuration of the process.
type Config struct {
	// Identity. Fail-closed: a process that cannot name its cell cannot make
	// residency decisions, so it does not start. ADR-0017 §2.10.
	Cell        string
	Region      string
	Environment string

	// Release-train versions, stamped by CI. They travel into telemetry as
	// resource attributes and into evidence manifests. ADR-0015 §2.6.
	TrainApp       string
	TrainContent   string
	TrainAI        string
	TrainAdapter   string
	TrainInfra     string
	TrainSchema    string
	TrainMigration string

	// HTTP surface.
	HTTPAddr            string
	HTTPReadTimeout     time.Duration
	HTTPWriteTimeout    time.Duration
	HTTPShutdownTimeout time.Duration

	// Database. This names where credentials live; it never carries them.
	// ADR-0017 §2.4.
	DatabaseURLRef string

	// Observability (ADR-0015). OTLPEndpoint is the cell-local collector's
	// OTLP/gRPC address; empty disables tracing, because a cell that exports
	// to a collector nobody deployed is a cell logging export failures forever.
	// A deployment opts in by naming its collector.
	OTLPEndpoint string
	// OTLPInsecure sends OTLP without TLS. Refused outside development.
	OTLPInsecure bool
	// TraceSampleRatio is the head-sampling ratio for everything ADR-0015
	// §2.5 does not force to be kept.
	TraceSampleRatio float64
	LogLevel         string

	// Session and cookie behaviour.
	//
	// SecureCookies is true everywhere the service is reached over TLS, which
	// is everywhere except a laptop. It sets the Secure flag and the __Host-
	// cookie prefix, and the two travel together because a browser silently
	// drops a __Host- cookie that is not Secure.
	SecureCookies bool
	// TrustProxy honours X-Forwarded-For for the recorded client address. It
	// is false unless the deployment actually sits behind a proxy that sets it,
	// because an unconditionally trusted header is one a client can forge.
	TrustProxy bool

	// Bootstrap. A cell with no tenants cannot be administered, because every
	// administrative endpoint requires an administrator. These provision the
	// first one at startup and are a no-op once it exists.
	//
	// BootstrapAdminPasswordRef names where the first administrator's password
	// lives; like DatabaseURLRef it is a reference, never the value.
	BootstrapTenant           string
	BootstrapTenantName       string
	BootstrapAdminEmail       string
	BootstrapAdminName        string
	BootstrapAdminPasswordRef string
	// BootstrapAdminExtraRoles are further roles for the bootstrap
	// administrator, granted on every start. Development only: ADMIN reads
	// no fiscal figure, so a local stack with one user needs another role to
	// see its own dashboard, and nowhere else should one person hold both.
	BootstrapAdminExtraRoles []string

	// Content names where this cell's signed rule bundle and the keyring that
	// verifies it live. Both or neither: a bundle directory with no keyring
	// would be content nobody could verify, and a keyring with no bundle
	// verifies nothing. Neither set is a cell with no content, which is a
	// legitimate deployment before A4 — it serves the administrative surface
	// and refuses determination with NO_CONTENT_BUNDLE.
	//
	// The bundle itself is not configuration (ADR-0017's four-way table): these
	// name *where* content lives, exactly as DatabaseURLRef names where a
	// credential lives.
	ContentDir     string
	ContentKeyring string

	// EvidenceDir roots the regional evidence object store — the filesystem
	// prototype of the retention-locked store (W1 lane D). A cell with content
	// must have one: a cell that can evaluate but not record would serve
	// quotes and fail every commit, which is a cell that looks healthy until
	// the first fiscal write. A cell with neither serves no determination.
	EvidenceDir string

	// Authoritative records whether this deployment may emit authoritative
	// fiscal output. It is false until A4 and is reported by /v1/capabilities,
	// so a client discovers it from the service rather than from a release
	// note. Setting it true is an authorization act, not a configuration
	// convenience.
	Authoritative bool

	// The Governed Model Gateway (ADR-0006). AIGatewayTarget is the Gateway's
	// gRPC address; empty is a cell with no Gateway, which answers every AI
	// call AI_GATEWAY_NOT_CONFIGURED and is a legitimate deployment.
	// AIGatewayTLSDir holds the workload's mTLS material (tls.crt, tls.key and
	// the Gateway CA, ca.crt), mounted from the cell's secret store; it names
	// where the material is, never the material. AIGatewayInsecure is a plain
	// connection, refused outside development. AIPolicyFile is the reviewed
	// AI-train registry the Go pre-check evaluates against — the same file the
	// Python Gateway loads.
	AIGatewayTarget   string
	AIGatewayTLSDir   string
	AIGatewayInsecure bool
	// AIGatewayDeadline defaults to 5s. The layers must keep this order, outside
	// to inside: the screen's request limit (frontend platform/client.ts) > this
	// deadline > the screen's "still waiting" line (frontend viewOfProposal.ts).
	// The Go path has been measured only with the fake runtime: about 30 to 40 ms
	// warm and about 217 ms on the first call. A real model has not been
	// measured. The 5s default stays until one is; do not guess a larger number.
	AIGatewayDeadline time.Duration
	AIPolicyFile      string
	// AIPromptProfiles, when set, names the prompt-profile file the Gateway
	// loads. The core fingerprints the prompt each explanation use case is
	// routed to, so a held explanation template is never served once its
	// prompt has changed. Empty: templates are keyed on the AI train alone.
	AIPromptProfiles string
	// OntologyApprovedList, when set, names an approved-ontology list file (the
	// format the Python Gateway reads). A proposed code not on it at decision
	// time is set aside for a person. Empty: no check.
	OntologyApprovedList string

	// Background decision explanation. With ExplainAuto, the cell explains
	// committed decisions after the fact, off the commit path, through the
	// same governed service a person's request uses. A decision whose rule
	// shape was explained before costs no model call. ExplainAutoMaxModelCalls
	// bounds the model calls of one pass (ZTAX-AIGOV-REQ-0066), and
	// ExplainAutoLookback how far back a pass looks, so switching it on does
	// not explain the cell's whole history.
	ExplainAuto              bool
	ExplainAutoInterval      time.Duration
	ExplainAutoLookback      time.Duration
	ExplainAutoMaxModelCalls int

	// Webhooks (W2 lane K). WebhookKeyRef names where the key that encrypts
	// webhook signing secrets at rest lives — a reference resolved through
	// internal/platform/secrets, never the key. Empty is a cell that serves no
	// webhooks: the surface answers 503 and the relay delivers nothing.
	// WebhookAllowPrivate lets a delivery reach a loopback or private address,
	// which the egress guard otherwise refuses; refused outside development,
	// because a webhook URL is a request the cell makes on a customer's say-so.
	WebhookKeyRef       string
	WebhookAllowPrivate bool

	// Period seals (ADR-0011 §2.4; EVID-001). SealKeyring is the
	// evidence-seal hierarchy's public keys (ADR-0017 §2.6) — not the content
	// keyring, even though both verify through kms. A cell with a keyring
	// verifies seals and proves inclusion. SealSigningKey and SealKeyID name
	// an in-process signing key, which kms refuses outside development; a
	// cell elsewhere seals through a KMS signer, and until one is wired it
	// verifies and does not seal.
	SealKeyring    string
	SealSigningKey string
	SealKeyID      string

	// LegalMatrix is the path of the LegalAuthorization matrix
	// (ZTAX-LEG-001 §4; ADR-LEG-001): legal content, reviewed and versioned
	// like any other. With none, every legally sensitive action is blocked.
	LegalMatrix string

	// MarketCatalogue is the path of the market research catalogue: the
	// global taxonomy's country profiles. It is research, never coverage;
	// with none, the dashboard reports only the markets content covers.
	MarketCatalogue string

	// WatchList is the path of the active pack's source watch list,
	// content/watch/<pack>.json. Optional; with none, no source is watched.
	WatchList string

	// Automatic source watch, off by default and refused outside development.
	// WatchAutoSite is the test website on this machine it reads. With
	// WatchAutoOfficial it reads the official pages on the watch list instead. That
	// alone is enough on a developer's own machine only: a hosted server does not
	// start with it unless WatchAutoOfficialHosted allows it there too, which
	// changes nothing else. WatchAutoTenants are the slugs of the tenants whose
	// sources it checks, and WatchAutoInterval how often it looks for one that is due.
	// WatchAutoTrialEvery, when set, is how often a trial looks at every source,
	// due or not, so that it does not take days. Such a look is recorded only when
	// it finds something new.
	WatchAuto               bool
	WatchAutoSite           string
	WatchAutoOfficial       bool
	WatchAutoOfficialHosted bool
	WatchAutoTenants        []string
	WatchAutoInterval       time.Duration
	WatchAutoTrialEvery     time.Duration

	// Email. SMTPAddr is the submission server as host:port: port 465 speaks
	// TLS from the first byte, any other port must offer STARTTLS, and mail
	// never travels in clear. SMTPPasswordRef names where the password lives —
	// a reference resolved through internal/platform/secrets, never the
	// password. Empty SMTPAddr is a cell that sends no mail: invitations and
	// password resets answer 503 and the contact form is closed.
	//
	// MailFrom is the From header, ContactTo where the public contact form
	// delivers, and PublicURL the address people open the app at — the base
	// of every link a message carries, so it is required with SMTPAddr.
	SMTPAddr        string
	SMTPUsername    string
	SMTPPasswordRef string
	MailFrom        string
	ContactTo       string
	PublicURL       string
}

// LocalSecretPrefix is the one recognised variable family whose members are not
// listed individually.
//
// internal/platform/secrets resolves a local://name reference by reading
// ZTAX_LOCAL_SECRET_NAME, and the set of names is a property of the deployment
// rather than of this build — so it cannot be enumerated here. The family is
// development-only: the resolver refuses local:// references outside
// development, so nothing in this family can be load-bearing in a cell.
//
// It is a deliberate hole in ADR-0017 §2.1's "an unknown ZTAX_ variable refuses
// to start", and it is kept as narrow as the rule allows: a typo in one of these
// names surfaces as an unresolvable reference at startup, which still fails
// closed, rather than as a silent default.
const LocalSecretPrefix = Prefix + "LOCAL_SECRET_"

// known lists every variable this process accepts, with whether it is required
// and its default. An environment variable under Prefix that is absent from this
// table — and outside LocalSecretPrefix — is a startup failure.
var known = map[string]struct {
	required bool
	def      string
}{
	"ZTAX_CELL":                         {required: true},
	"ZTAX_REGION":                       {required: true},
	"ZTAX_ENVIRONMENT":                  {required: true},
	"ZTAX_TRAIN_APP":                    {required: true},
	"ZTAX_TRAIN_CONTENT":                {required: true},
	"ZTAX_TRAIN_AI":                     {required: true},
	"ZTAX_TRAIN_ADAPTER":                {required: true},
	"ZTAX_TRAIN_INFRA":                  {required: true},
	"ZTAX_TRAIN_SCHEMA":                 {required: true},
	"ZTAX_TRAIN_MIGRATION":              {required: true},
	"ZTAX_DATABASE_URL_REF":             {required: true},
	"ZTAX_HTTP_ADDR":                    {def: ":8080"},
	"ZTAX_HTTP_READ_TIMEOUT":            {def: "10s"},
	"ZTAX_HTTP_WRITE_TIMEOUT":           {def: "30s"},
	"ZTAX_HTTP_SHUTDOWN_TIMEOUT":        {def: "30s"},
	"ZTAX_OTLP_ENDPOINT":                {def: ""},
	"ZTAX_OTLP_INSECURE":                {def: "false"},
	"ZTAX_TRACE_SAMPLE_RATIO":           {def: "0.1"},
	"ZTAX_LOG_LEVEL":                    {def: "info"},
	"ZTAX_SECURE_COOKIES":               {def: "true"},
	"ZTAX_TRUST_PROXY":                  {def: "false"},
	"ZTAX_AUTHORITATIVE":                {def: "false"},
	"ZTAX_CONTENT_DIR":                  {def: ""},
	"ZTAX_CONTENT_KEYRING":              {def: ""},
	"ZTAX_EVIDENCE_DIR":                 {def: ""},
	"ZTAX_AI_GATEWAY_TARGET":            {def: ""},
	"ZTAX_AI_GATEWAY_TLS_DIR":           {def: ""},
	"ZTAX_AI_GATEWAY_INSECURE":          {def: "false"},
	"ZTAX_AI_GATEWAY_DEADLINE":          {def: "5s"}, // order: screen limit > this > slow line; see Config.AIGatewayDeadline
	"ZTAX_AI_POLICY_FILE":               {def: ""},
	"ZTAX_AI_PROMPT_PROFILES":           {def: ""},
	"ZTAX_ONTOLOGY_APPROVED_LIST":       {def: ""},
	"ZTAX_EXPLAIN_AUTO":                 {def: "false"},
	"ZTAX_EXPLAIN_AUTO_INTERVAL":        {def: "30s"},
	"ZTAX_EXPLAIN_AUTO_LOOKBACK":        {def: "24h"},
	"ZTAX_EXPLAIN_AUTO_MAX_MODEL_CALLS": {def: "5"},
	"ZTAX_WEBHOOK_KEY_REF":              {def: ""},
	"ZTAX_WEBHOOK_ALLOW_PRIVATE":        {def: "false"},
	"ZTAX_SEAL_KEYRING":                 {def: ""},
	"ZTAX_SEAL_SIGNING_KEY":             {def: ""},
	"ZTAX_SEAL_KEY_ID":                  {def: ""},
	"ZTAX_LEGAL_MATRIX":                 {def: ""},
	"ZTAX_MARKET_CATALOGUE":             {def: ""},
	"ZTAX_WATCH_LIST":                   {def: ""},
	"ZTAX_WATCH_AUTO":                   {def: "false"},
	"ZTAX_WATCH_AUTO_SITE":              {def: ""},
	"ZTAX_WATCH_AUTO_OFFICIAL":          {def: "false"},
	"ZTAX_WATCH_AUTO_OFFICIAL_HOSTED":   {def: "false"},
	"ZTAX_WATCH_AUTO_TENANTS":           {def: ""},
	"ZTAX_WATCH_AUTO_INTERVAL":          {def: "1m"},
	"ZTAX_WATCH_AUTO_TRIAL_EVERY":       {def: ""},
	"ZTAX_SMTP_ADDR":                    {def: ""},
	"ZTAX_SMTP_USERNAME":                {def: ""},
	"ZTAX_SMTP_PASSWORD_REF":            {def: ""},
	"ZTAX_MAIL_FROM":                    {def: ""},
	"ZTAX_CONTACT_TO":                   {def: ""},
	"ZTAX_PUBLIC_URL":                   {def: ""},
	"ZTAX_BOOTSTRAP_TENANT":             {def: ""},
	"ZTAX_BOOTSTRAP_TENANT_NAME":        {def: ""},
	"ZTAX_BOOTSTRAP_ADMIN_EMAIL":        {def: ""},
	"ZTAX_BOOTSTRAP_ADMIN_NAME":         {def: ""},
	"ZTAX_BOOTSTRAP_ADMIN_PASSWORD_REF": {def: ""},
	"ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES":  {def: ""},
}

// Load reads and validates configuration from the environment. It is called
// once, from main. The returned Config is never mutated.
func Load() (Config, error) {
	var problems []string

	// Reject unknown ZTAX_ variables before reading anything, so a typo is
	// reported as a typo rather than as a missing required value.
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(name, Prefix) {
			continue
		}
		if strings.HasPrefix(name, LocalSecretPrefix) {
			continue
		}
		if _, recognised := known[name]; !recognised {
			problems = append(problems, fmt.Sprintf("unrecognised variable %s", name))
		}
	}

	get := func(name string) string {
		spec := known[name]
		v, set := os.LookupEnv(name)
		if !set || v == "" {
			if spec.required {
				problems = append(problems, fmt.Sprintf("%s is required", name))
				return ""
			}
			return spec.def
		}
		return v
	}

	duration := func(name string) time.Duration {
		raw := get(name)
		d, err := time.ParseDuration(raw)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %q is not a duration", name, raw))
			return 0
		}
		if d <= 0 {
			problems = append(problems, fmt.Sprintf("%s: must be positive, got %s", name, d))
			return 0
		}
		return d
	}

	ratio := func(name string) float64 {
		raw := get(name)
		r, err := strconv.ParseFloat(raw, 64)
		if err != nil || r < 0 || r > 1 {
			problems = append(problems, fmt.Sprintf("%s: %q is not a ratio between 0 and 1", name, raw))
			return 0
		}
		return r
	}
	count := func(name string) int {
		raw := get(name)
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 1000 {
			problems = append(problems, fmt.Sprintf("%s: %q is not a whole number from 1 to 1000", name, raw))
			return 0
		}
		return n
	}
	boolean := func(name string) bool {
		switch v := get(name); v {
		case "true":
			return true
		case "false", "":
			return false
		default:
			// Not a tolerant parse: "yes", "1" and "TRUE" are all things
			// somebody meant as true, and guessing which is how a security flag
			// ends up silently off.
			problems = append(problems, fmt.Sprintf("%s: %q is not true or false", name, v))
			return false
		}
	}
	// list reads a comma-separated value; empty items are dropped, so a
	// trailing comma is not a value nobody meant.
	list := func(name string) []string {
		var out []string
		for _, v := range strings.Split(get(name), ",") {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
		return out
	}

	c := Config{
		Cell:                get("ZTAX_CELL"),
		Region:              get("ZTAX_REGION"),
		Environment:         get("ZTAX_ENVIRONMENT"),
		TrainApp:            get("ZTAX_TRAIN_APP"),
		TrainContent:        get("ZTAX_TRAIN_CONTENT"),
		TrainAI:             get("ZTAX_TRAIN_AI"),
		TrainAdapter:        get("ZTAX_TRAIN_ADAPTER"),
		TrainInfra:          get("ZTAX_TRAIN_INFRA"),
		TrainSchema:         get("ZTAX_TRAIN_SCHEMA"),
		TrainMigration:      get("ZTAX_TRAIN_MIGRATION"),
		DatabaseURLRef:      get("ZTAX_DATABASE_URL_REF"),
		HTTPAddr:            get("ZTAX_HTTP_ADDR"),
		HTTPReadTimeout:     duration("ZTAX_HTTP_READ_TIMEOUT"),
		HTTPWriteTimeout:    duration("ZTAX_HTTP_WRITE_TIMEOUT"),
		HTTPShutdownTimeout: duration("ZTAX_HTTP_SHUTDOWN_TIMEOUT"),
		OTLPEndpoint:        get("ZTAX_OTLP_ENDPOINT"),
		OTLPInsecure:        boolean("ZTAX_OTLP_INSECURE"),
		TraceSampleRatio:    ratio("ZTAX_TRACE_SAMPLE_RATIO"),
		LogLevel:            get("ZTAX_LOG_LEVEL"),

		ContentDir:     get("ZTAX_CONTENT_DIR"),
		ContentKeyring: get("ZTAX_CONTENT_KEYRING"),
		EvidenceDir:    get("ZTAX_EVIDENCE_DIR"),

		SecureCookies: boolean("ZTAX_SECURE_COOKIES"),
		TrustProxy:    boolean("ZTAX_TRUST_PROXY"),
		Authoritative: boolean("ZTAX_AUTHORITATIVE"),

		AIGatewayTarget:   get("ZTAX_AI_GATEWAY_TARGET"),
		AIGatewayTLSDir:   get("ZTAX_AI_GATEWAY_TLS_DIR"),
		AIGatewayInsecure: boolean("ZTAX_AI_GATEWAY_INSECURE"),
		AIGatewayDeadline: duration("ZTAX_AI_GATEWAY_DEADLINE"),

		ExplainAuto:              boolean("ZTAX_EXPLAIN_AUTO"),
		ExplainAutoInterval:      duration("ZTAX_EXPLAIN_AUTO_INTERVAL"),
		ExplainAutoLookback:      duration("ZTAX_EXPLAIN_AUTO_LOOKBACK"),
		ExplainAutoMaxModelCalls: count("ZTAX_EXPLAIN_AUTO_MAX_MODEL_CALLS"),
		AIPolicyFile:             get("ZTAX_AI_POLICY_FILE"),
		AIPromptProfiles:         get("ZTAX_AI_PROMPT_PROFILES"),

		OntologyApprovedList: get("ZTAX_ONTOLOGY_APPROVED_LIST"),

		WebhookKeyRef:       get("ZTAX_WEBHOOK_KEY_REF"),
		WebhookAllowPrivate: boolean("ZTAX_WEBHOOK_ALLOW_PRIVATE"),

		SealKeyring:    get("ZTAX_SEAL_KEYRING"),
		SealSigningKey: get("ZTAX_SEAL_SIGNING_KEY"),
		SealKeyID:      get("ZTAX_SEAL_KEY_ID"),

		LegalMatrix:     get("ZTAX_LEGAL_MATRIX"),
		MarketCatalogue: get("ZTAX_MARKET_CATALOGUE"),
		WatchList:       get("ZTAX_WATCH_LIST"),

		WatchAuto:               boolean("ZTAX_WATCH_AUTO"),
		WatchAutoSite:           get("ZTAX_WATCH_AUTO_SITE"),
		WatchAutoOfficial:       boolean("ZTAX_WATCH_AUTO_OFFICIAL"),
		WatchAutoOfficialHosted: boolean("ZTAX_WATCH_AUTO_OFFICIAL_HOSTED"),
		WatchAutoTenants:        list("ZTAX_WATCH_AUTO_TENANTS"),
		WatchAutoInterval:       duration("ZTAX_WATCH_AUTO_INTERVAL"),

		SMTPAddr:        get("ZTAX_SMTP_ADDR"),
		SMTPUsername:    get("ZTAX_SMTP_USERNAME"),
		SMTPPasswordRef: get("ZTAX_SMTP_PASSWORD_REF"),
		MailFrom:        get("ZTAX_MAIL_FROM"),
		ContactTo:       get("ZTAX_CONTACT_TO"),
		PublicURL:       get("ZTAX_PUBLIC_URL"),

		BootstrapTenant:           get("ZTAX_BOOTSTRAP_TENANT"),
		BootstrapTenantName:       get("ZTAX_BOOTSTRAP_TENANT_NAME"),
		BootstrapAdminEmail:       get("ZTAX_BOOTSTRAP_ADMIN_EMAIL"),
		BootstrapAdminName:        get("ZTAX_BOOTSTRAP_ADMIN_NAME"),
		BootstrapAdminPasswordRef: get("ZTAX_BOOTSTRAP_ADMIN_PASSWORD_REF"),
		BootstrapAdminExtraRoles:  list("ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES"),
	}

	// A deployment claiming authority outside development is refused here
	// rather than at the point of emitting a decision. No authoritative fiscal
	// output is permitted before A4, and a misconfiguration should stop the
	// process rather than produce one filed figure.
	if c.Authoritative && c.Environment != "production" {
		problems = append(problems, fmt.Sprintf(
			"ZTAX_AUTHORITATIVE: refused in environment %q; authoritative output requires A4 in production", c.Environment))
	}

	if (c.ContentDir == "") != (c.ContentKeyring == "") {
		// Failing closed here rather than at load: a cell that started with a
		// content directory and no keyring would either run unverified content
		// or refuse every bundle, and both are worse than not starting.
		problems = append(problems,
			"ZTAX_CONTENT_DIR and ZTAX_CONTENT_KEYRING are set together or not at all; content is never loaded unverified (ADR-0005 §2.6)")
	}
	if c.ContentDir != "" && c.EvidenceDir == "" {
		problems = append(problems,
			"ZTAX_EVIDENCE_DIR is required with ZTAX_CONTENT_DIR; a cell that can evaluate records what it decides (ADR-0011 §2.8)")
	}

	// The Gateway boundary is mTLS (ADR-0006 §2.1). A target needs either the
	// mTLS material or, in development only, the explicit plaintext flag, and
	// a registry to pre-check against.
	if c.AIGatewayTarget != "" {
		switch {
		case c.AIGatewayTLSDir != "" && c.AIGatewayInsecure:
			problems = append(problems, "ZTAX_AI_GATEWAY_TLS_DIR and ZTAX_AI_GATEWAY_INSECURE are exclusive")
		case c.AIGatewayTLSDir == "" && !c.AIGatewayInsecure:
			problems = append(problems,
				"ZTAX_AI_GATEWAY_TARGET needs ZTAX_AI_GATEWAY_TLS_DIR; the Gateway boundary is mTLS (ADR-0006 §2.1)")
		}
		if c.AIPolicyFile == "" {
			problems = append(problems,
				"ZTAX_AI_GATEWAY_TARGET needs ZTAX_AI_POLICY_FILE; the pre-check evaluates against the reviewed registry")
		}
	}
	if c.AIGatewayInsecure && c.Environment != "development" {
		problems = append(problems, fmt.Sprintf(
			"ZTAX_AI_GATEWAY_INSECURE: refused in environment %q; the Gateway boundary is mTLS", c.Environment))
	}

	// A webhook that may reach the cell's own network is server-side request
	// forgery with a configuration flag (ZTAX-SEC-001). Local development
	// needs it to point a webhook at a listener on the laptop; nothing else
	// does.
	if c.WebhookAllowPrivate && c.Environment != "development" {
		problems = append(problems, fmt.Sprintf(
			"ZTAX_WEBHOOK_ALLOW_PRIVATE: refused in environment %q; webhook egress never reaches private addresses", c.Environment))
	}

	// The automatic source watch is for development deployments, the hosted one
	// included. It reads a test website, or the official ones when that is asked for
	// by name.
	if get("ZTAX_WATCH_AUTO_TRIAL_EVERY") != "" {
		if c.WatchAutoTrialEvery = duration("ZTAX_WATCH_AUTO_TRIAL_EVERY"); c.WatchAutoTrialEvery > 0 && c.WatchAutoTrialEvery < time.Minute {
			problems = append(problems, "ZTAX_WATCH_AUTO_TRIAL_EVERY: must be at least 1m")
		}
	}
	if c.WatchAuto {
		if c.Environment != "development" {
			problems = append(problems, fmt.Sprintf(
				"ZTAX_WATCH_AUTO: refused in environment %q; it is for development deployments", c.Environment))
		}
		if c.WatchList == "" || (c.WatchAutoSite == "" && !c.WatchAutoOfficial) || len(c.WatchAutoTenants) == 0 {
			problems = append(problems,
				"ZTAX_WATCH_AUTO needs ZTAX_WATCH_LIST, ZTAX_WATCH_AUTO_TENANTS and either ZTAX_WATCH_AUTO_SITE or ZTAX_WATCH_AUTO_OFFICIAL")
		}
	}
	if c.WatchAutoOfficial {
		if !c.WatchAuto {
			problems = append(problems, "ZTAX_WATCH_AUTO_OFFICIAL needs ZTAX_WATCH_AUTO")
		}
		if c.WatchAutoSite != "" {
			problems = append(problems, "ZTAX_WATCH_AUTO_OFFICIAL and ZTAX_WATCH_AUTO_SITE are exclusive; sample and official pages do not mix")
		}
		if get("ZTAX_WATCH_AUTO_TRIAL_EVERY") != "" {
			problems = append(problems, "ZTAX_WATCH_AUTO_OFFICIAL: refused with ZTAX_WATCH_AUTO_TRIAL_EVERY; an official website is read no more often than the watch list says")
		}
		// "development" is not enough to know a laptop by: the shared VM runs as
		// development too. Its people open it at a public address.
		u, err := url.Parse(c.PublicURL)
		laptop := err == nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
		if !laptop && !c.WatchAutoOfficialHosted {
			problems = append(problems,
				"ZTAX_WATCH_AUTO_OFFICIAL: refused unless ZTAX_PUBLIC_URL is on localhost, or ZTAX_WATCH_AUTO_OFFICIAL_HOSTED allows it on a hosted server")
		}
	}
	if c.WatchAutoOfficialHosted && !c.WatchAutoOfficial {
		problems = append(problems, "ZTAX_WATCH_AUTO_OFFICIAL_HOSTED needs ZTAX_WATCH_AUTO_OFFICIAL; it only says where that may run")
	}

	// One person holding ADMIN and a fiscal role is the separation of duties
	// the route table exists to prevent; a laptop with one user is the only
	// place it is tolerated.
	if len(c.BootstrapAdminExtraRoles) > 0 {
		if c.Environment != "development" {
			problems = append(problems, fmt.Sprintf(
				"ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES: refused in environment %q; ADMIN never holds a fiscal role outside development", c.Environment))
		}
		for _, r := range c.BootstrapAdminExtraRoles {
			if r != "OPERATOR" && r != "ANALYST" && r != "AUDITOR" {
				problems = append(problems, fmt.Sprintf(
					"ZTAX_BOOTSTRAP_ADMIN_EXTRA_ROLES: %q is not OPERATOR, ANALYST or AUDITOR", r))
			}
		}
	}

	// A signing key without the keyring that verifies it would seal what this
	// cell could not then verify, and without an identifier its signatures
	// could not name their key after a rotation (ADR-0017 §2.7).
	if c.SealSigningKey != "" && (c.SealKeyring == "" || c.SealKeyID == "") {
		problems = append(problems, "ZTAX_SEAL_SIGNING_KEY needs ZTAX_SEAL_KEYRING and ZTAX_SEAL_KEY_ID")
	}
	if c.SealKeyring != "" && c.EvidenceDir == "" {
		problems = append(problems, "ZTAX_SEAL_KEYRING needs ZTAX_EVIDENCE_DIR; a seal is verified against the evidence it covers")
	}

	// A mailer half-configured would fail at the first invitation rather than
	// at startup, and a link built on no base URL leads nowhere.
	if c.SMTPAddr != "" {
		if _, port, err := net.SplitHostPort(c.SMTPAddr); err != nil || port == "" {
			problems = append(problems, fmt.Sprintf("ZTAX_SMTP_ADDR: %q is not host:port", c.SMTPAddr))
		}
		if c.SMTPUsername == "" || c.SMTPPasswordRef == "" {
			problems = append(problems, "ZTAX_SMTP_ADDR needs ZTAX_SMTP_USERNAME and ZTAX_SMTP_PASSWORD_REF")
		}
		if c.MailFrom == "" {
			problems = append(problems, "ZTAX_SMTP_ADDR needs ZTAX_MAIL_FROM")
		} else if _, err := mail.ParseAddress(c.MailFrom); err != nil {
			problems = append(problems, fmt.Sprintf("ZTAX_MAIL_FROM: %q is not an address", c.MailFrom))
		}
		if c.PublicURL == "" {
			problems = append(problems, "ZTAX_SMTP_ADDR needs ZTAX_PUBLIC_URL; every link a message carries starts there")
		}
	}
	if c.ContactTo != "" {
		if _, err := mail.ParseAddress(c.ContactTo); err != nil {
			problems = append(problems, fmt.Sprintf("ZTAX_CONTACT_TO: %q is not an address", c.ContactTo))
		}
	}
	if c.PublicURL != "" {
		u, err := url.Parse(c.PublicURL)
		switch {
		case err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http"):
			problems = append(problems, fmt.Sprintf("ZTAX_PUBLIC_URL: %q is not an http(s) URL", c.PublicURL))
		case u.Scheme != "https" && c.Environment != "development":
			// A set-password link over plain HTTP hands the token to anyone
			// on the path.
			problems = append(problems, fmt.Sprintf(
				"ZTAX_PUBLIC_URL: refused as http in environment %q; emailed links carry credentials", c.Environment))
		}
	}

	// Telemetry in clear is a development affordance for the same reason.
	if c.OTLPInsecure && c.Environment != "development" {
		problems = append(problems, fmt.Sprintf(
			"ZTAX_OTLP_INSECURE: refused in environment %q; telemetry leaves the process and is sent over TLS", c.Environment))
	}

	// Plain-HTTP cookies are a development affordance, and saying so at startup
	// is cheaper than discovering it in a penetration test.
	if !c.SecureCookies && c.Environment != "development" {
		problems = append(problems, fmt.Sprintf(
			"ZTAX_SECURE_COOKIES: refused as false in environment %q; the session cookie would travel in clear", c.Environment))
	}

	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		problems = append(problems, fmt.Sprintf("ZTAX_LOG_LEVEL: %q is not a level", c.LogLevel))
	}

	if len(problems) > 0 {
		return Config{}, fmt.Errorf("config: %w:\n  - %s",
			ErrInvalid, strings.Join(problems, "\n  - "))
	}
	return c, nil
}

// ErrInvalid is the sentinel for a configuration that will not start a process.
var ErrInvalid = errors.New("invalid configuration")

// LogAttrs renders the effective configuration for the single startup log line.
// Nothing here carries a secret: DatabaseURLRef names where a credential lives,
// not what it is. ADR-0017 §2.9.
func (c Config) LogAttrs() []any {
	return []any{
		"cell", c.Cell,
		"region", c.Region,
		"environment", c.Environment,
		"train.app", c.TrainApp,
		"train.content", c.TrainContent,
		"train.ai", c.TrainAI,
		"train.adapter", c.TrainAdapter,
		"train.infra", c.TrainInfra,
		"train.schema", c.TrainSchema,
		"train.migration", c.TrainMigration,
		"http.addr", c.HTTPAddr,
		"http.read_timeout", c.HTTPReadTimeout.String(),
		"http.write_timeout", c.HTTPWriteTimeout.String(),
		"otlp.endpoint", c.OTLPEndpoint,
		"otlp.insecure", c.OTLPInsecure,
		"trace.sample_ratio", strconv.FormatFloat(c.TraceSampleRatio, 'f', -1, 64),
		"log.level", c.LogLevel,
		"database.url_ref", c.DatabaseURLRef,
		"content.dir", c.ContentDir,
		"content.keyring", c.ContentKeyring,
		"evidence.dir", c.EvidenceDir,
		"secure_cookies", c.SecureCookies,
		"trust_proxy", c.TrustProxy,
		"authoritative", c.Authoritative,
		"ai_gateway.target", c.AIGatewayTarget,
		"ai_gateway.mtls", c.AIGatewayTLSDir != "",
		"ai_gateway.deadline", c.AIGatewayDeadline.String(),
		"ai_policy.file", c.AIPolicyFile,
		"webhook.key_ref", c.WebhookKeyRef,
		"webhook.allow_private", c.WebhookAllowPrivate,
		"seal.keyring", c.SealKeyring,
		"seal.signing", c.SealSigningKey != "",
		"seal.key_id", c.SealKeyID,
		"legal.matrix", c.LegalMatrix,
		"market.catalogue", c.MarketCatalogue,
		"watch.list", c.WatchList,
		"watch.auto", c.WatchAuto,
		"watch.auto_official", c.WatchAutoOfficial,
		"smtp.addr", c.SMTPAddr,
		"smtp.password_ref", c.SMTPPasswordRef,
		"mail.from", c.MailFrom,
		"public_url", c.PublicURL,
		"known_vars", strconv.Itoa(len(known)),
	}
}
