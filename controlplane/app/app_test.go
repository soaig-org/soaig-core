package app_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/alerts"
	"github.com/soaig-org/soaig-core/controlplane/app"
	"github.com/soaig-org/soaig-core/controlplane/siem"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/syncpb"
	"github.com/soaig-org/soaig-core/internal/testdb"
	"github.com/soaig-org/soaig-core/internal/testkube"
)

const token = "test-token-test-token-test-token"

var logger = slog.New(slog.NewTextHandler(io.Discard, nil))

func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestConfigFromEnv(t *testing.T) {
	c, err := app.ConfigFromEnv(environment(map[string]string{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_ADMIN_LISTEN": ":9", "SOAIG_JOIN_TOKEN_FILE": "/join/token",
		"SOAIG_KUBERNETES_SERVICE_ACCOUNTS": "a:b,c:d", "SOAIG_KUBERNETES_WORKSPACES": "a:ingress=kubernetes", "SOAIG_ADMIN_TLS_LISTEN": ":10", "KUBERNETES_SERVICE_HOST": "10.0.0.1", "KUBERNETES_SERVICE_PORT": "443"}))
	want := app.Config{DatabaseURL: "postgres://x", AdminToken: token, AdminListen: ":9", SyncListen: ":8005", TLSDir: "/etc/soaig/tls", JoinTokenFile: "/join/token", PortalDir: "/usr/share/soaig/portal", UpdateCheck: true,
		SessionDuration: 12 * time.Hour, IdleTimeout: 30 * time.Minute, HSTS: true, HTTPSOnly: true, AuditRetention: 365 * 24 * time.Hour,
		Undecided:       []string{"SOAIG_ADMIN_HSTS", "SOAIG_ADMIN_HTTPS_ONLY", "SOAIG_AUDIT_RETENTION_DAYS", "SOAIG_SESSION_IDLE_MINUTES"},
		ServiceAccounts: []string{"a:b", "c:d"}, Controllers: map[string]string{"a:ingress": "kubernetes"}, AdminTLSListen: ":10", KubernetesAPI: "10.0.0.1:443", AccountDir: kubernetes.AccountDir,
		CertificateAuthority: "https://acme-v02.api.letsencrypt.org/directory",
		Marketplace:          marketplace.Official, MarketplaceKeys: c.MarketplaceKeys, Settings: c.Settings}
	if err != nil || len(c.MarketplaceKeys) != 1 || !reflect.DeepEqual(c, want) {
		t.Errorf("%+v, %v", c, err)
	}
	for _, values := range []map[string]string{
		{"SOAIG_ADMIN_TOKEN": token},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": "short"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_PORTAL": "yes"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_UPDATE_CHECK": "false"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_MONITORING": "yes"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_MARKETPLACE_KEYS": "none"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_MCP": "1"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_ACME_DIRECTORY": "http://authority.test"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_SMTP_SERVER": "smtp.example.com"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_KUBERNETES_SERVICE_ACCOUNTS": "a:b,c"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_KUBERNETES_WORKSPACES": "a:b=not valid"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_KUBERNETES_WORKSPACES": "a=kubernetes"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_ADMIN_ALLOWED_IPS": "10.0.0.0/33"},
		{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_ADMIN_TRUSTED_PROXIES": "proxy.local"},
	} {
		if _, err := app.ConfigFromEnv(environment(values)); err == nil {
			t.Errorf("%v is accepted", values)
		}
	}
}

func TestEveryProblemAtOnce(t *testing.T) {
	_, err := app.ConfigFromEnv(environment(map[string]string{"SOAIG_ADMIN_TOKEN": "short", "SOAIG_PORTAL": "yes", "SOAIG_MCP": "1"}))
	if err == nil {
		t.Fatal("accepted")
	}
	for _, name := range []string{"SOAIG_DATABASE_URL", "SOAIG_ADMIN_TOKEN", "SOAIG_PORTAL", "SOAIG_MCP"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s is not in %q", name, err)
		}
	}
}

func TestSettings(t *testing.T) {
	required := map[string]string{"SOAIG_DATABASE_URL": "postgres://user:hush@x", "SOAIG_ADMIN_TOKEN": token}
	c, err := app.ConfigFromEnv(environment(required))
	if err != nil {
		t.Fatal(err)
	}
	explicit := maps.Clone(required)
	for _, setting := range c.Settings {
		if _, needed := required[setting.Name]; needed != setting.Changed {
			t.Errorf("%+v", setting)
		}
		if strings.Contains(setting.Value, "hush") || strings.Contains(setting.Value, token) {
			t.Errorf("%s tells a secret", setting.Name)
		}
		if setting.Default != "" {
			explicit[setting.Name] = setting.Default
		}
	}
	// The defaults that are shown are the ones that apply.
	c.Undecided = nil
	if same, err := app.ConfigFromEnv(environment(explicit)); err != nil || !reflect.DeepEqual(same, c) {
		t.Errorf("%+v, %v", same, err)
	}

	required["SOAIG_MCP"] = "on"
	if c, err = app.ConfigFromEnv(environment(required)); err != nil {
		t.Fatal(err)
	}
	for _, setting := range c.Settings {
		if setting.Name == "SOAIG_MONITORING" && (setting.Value != "on" || !setting.Changed) {
			t.Errorf("the agents turn the monitoring on: %+v", setting)
		}
	}
}

func TestTheAdministratorTokenIsOptional(t *testing.T) {
	c, err := app.ConfigFromEnv(environment(map[string]string{"SOAIG_DATABASE_URL": "postgres://x"}))
	if err != nil || c.AdminToken != "" {
		t.Errorf("%+v, %v", c, err)
	}
}

func TestWhatCanBeTurnedOff(t *testing.T) {
	c, err := app.ConfigFromEnv(environment(map[string]string{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_PORTAL": "off", "SOAIG_UPDATE_CHECK": "off", "SOAIG_MARKETPLACE": "off"}))
	if err != nil || c.PortalDir != "" || c.Marketplace != "" || c.UpdateCheck {
		t.Errorf("%+v, %v", c, err)
	}
}

func TestMonitoringFromEnv(t *testing.T) {
	for _, test := range []struct {
		monitoring, mcp   string
		monitored, agents bool
	}{{"", "", false, false}, {"on", "", true, false}, {"", "on", true, true}, {"off", "off", false, false}} {
		c, err := app.ConfigFromEnv(environment(map[string]string{
			"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_MONITORING": test.monitoring, "SOAIG_MCP": test.mcp,
		}))
		if err != nil || c.Monitoring != test.monitored || c.MCP != test.agents {
			t.Errorf("%+v: %+v, %v", test, c, err)
		}
	}
}

func TestSMTPFromEnv(t *testing.T) {
	with := func(changes map[string]string) (app.Config, error) {
		values := map[string]string{
			"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_SMTP_SERVER": "smtp.example.com:465",
			"SOAIG_SMTP_FROM": "soaig@example.com", "SOAIG_SMTP_USERNAME": "soaig", "SOAIG_SMTP_PASSWORD": "x",
		}
		maps.Copy(values, changes)
		return app.ConfigFromEnv(environment(values))
	}
	c, err := with(nil)
	want := &alerts.Server{Host: "smtp.example.com", Port: "465", From: "soaig@example.com", Username: "soaig", Password: "x", Implicit: true, Timeout: 30 * time.Second}
	if err != nil || !c.Monitoring || !reflect.DeepEqual(c.SMTP, want) {
		t.Errorf("%+v, %v", c.SMTP, err)
	}
	if c, err = with(map[string]string{"SOAIG_SMTP_TLS": "off", "SOAIG_SMTP_USERNAME": "", "SOAIG_SMTP_PASSWORD": ""}); err != nil || !c.SMTP.Plain {
		t.Errorf("%+v, %v", c.SMTP, err)
	}
	for _, changes := range []map[string]string{
		{"SOAIG_SMTP_TLS": "yes"}, {"SOAIG_SMTP_TLS": "off"}, {"SOAIG_SMTP_FROM": ""}, {"SOAIG_SMTP_PASSWORD": ""}, {"SOAIG_SMTP_SERVER": ":25"},
	} {
		if _, err := with(changes); err == nil {
			t.Errorf("%v is accepted", changes)
		}
	}
}

func TestSIEMFromEnv(t *testing.T) {
	with := func(changes map[string]string) (app.Config, error) {
		values := map[string]string{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token}
		maps.Copy(values, changes)
		return app.ConfigFromEnv(environment(values))
	}
	if c, err := with(nil); err != nil || c.SIEM != nil || c.Monitoring {
		t.Errorf("%+v, %v", c, err)
	}
	if c, err := with(map[string]string{"SOAIG_SIEM_URL": "https://siem.example.com/events", "SOAIG_SIEM_FORMAT": "splunk"}); err != nil || c.SIEM == nil || !c.Monitoring {
		t.Errorf("%+v, %v", c, err)
	}
	if c, err := with(map[string]string{"SOAIG_SIEM_URL": "http://siem.internal"}); err != nil || c.SIEM.Encrypted() {
		t.Errorf("an address in HTTP: %+v, %v", c.SIEM, err)
	}
	if _, err := with(map[string]string{"SOAIG_SIEM_URL": "siem.example.com"}); err == nil {
		t.Error("an address without scheme is accepted")
	}
}

func TestRunWithASIEMInClear(t *testing.T) {
	receiver, err := siem.NewReceiver(siem.Settings{URL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	config := app.Config{
		DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: filepath.Join(certificates(t), "control-plane"),
		AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0", SIEM: receiver, AuditRetention: 24 * time.Hour,
	}
	var logs bytes.Buffer
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	if err := app.Run(ctx, config, slog.New(slog.NewTextHandler(&logs, nil)), func(_, _ net.Addr) { stop() }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "without TLS") {
		t.Errorf("no warning in %s", &logs)
	}
}

func TestSessionsFromEnv(t *testing.T) {
	with := func(name, value string) (app.Config, error) {
		return app.ConfigFromEnv(environment(map[string]string{"SOAIG_DATABASE_URL": "postgres://x", name: value}))
	}
	if c, err := with("", ""); err != nil || c.SessionDuration != 12*time.Hour || c.IdleTimeout != 30*time.Minute || !c.HSTS || !c.HTTPSOnly {
		t.Errorf("%+v, %v", c, err)
	}
	if c, err := with("SOAIG_SESSION_HOURS", "8"); err != nil || c.SessionDuration != 8*time.Hour {
		t.Errorf("%v, %v", c.SessionDuration, err)
	}
	if c, err := with("SOAIG_SESSION_IDLE_MINUTES", "15"); err != nil || c.IdleTimeout != 15*time.Minute {
		t.Errorf("%v, %v", c.IdleTimeout, err)
	}
	if c, err := with("SOAIG_SESSION_IDLE_MINUTES", "off"); err != nil || c.IdleTimeout != 0 {
		t.Errorf("%v, %v", c.IdleTimeout, err)
	}
	if c, err := with("SOAIG_ADMIN_HSTS", "off"); err != nil || c.HSTS {
		t.Errorf("%v, %v", c.HSTS, err)
	}
	if c, err := with("SOAIG_ADMIN_HTTPS_ONLY", "off"); err != nil || c.HTTPSOnly {
		t.Errorf("%v, %v", c.HTTPSOnly, err)
	}
	for name, values := range map[string][]string{
		"SOAIG_SESSION_HOURS": {"0", "169", "12h", "off"}, "SOAIG_SESSION_IDLE_MINUTES": {"4", "never"}, "SOAIG_ADMIN_HSTS": {"yes"}, "SOAIG_ADMIN_HTTPS_ONLY": {"yes"},
	} {
		for _, value := range values {
			if _, err := with(name, value); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s=%s: %v", name, value, err)
			}
		}
	}
}

func TestAuditRetentionFromEnv(t *testing.T) {
	for value, want := range map[string]time.Duration{"": 365 * 24 * time.Hour, "off": 0, "7": 7 * 24 * time.Hour, "365": 365 * 24 * time.Hour, "6": -1, "36501": -1, "a year": -1} {
		c, err := app.ConfigFromEnv(environment(map[string]string{"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_AUDIT_RETENTION_DAYS": value}))
		if refused := err != nil; refused != (want < 0) || !refused && c.AuditRetention != want {
			t.Errorf("%q: %v, %v", value, c.AuditRetention, err)
		}
	}
}

func TestAllowedAddresses(t *testing.T) {
	c, err := app.ConfigFromEnv(environment(map[string]string{
		"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token,
		"SOAIG_ADMIN_ALLOWED_IPS": "10.0.0.0/8, 192.0.2.7,", "SOAIG_ADMIN_TRUSTED_PROXIES": "2001:db8::1",
	}))
	want := adminapi.Addresses{
		Allowed:        []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.0.2.7/32")},
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("2001:db8::1/128")},
	}
	if err != nil || !reflect.DeepEqual(c.Addresses, want) {
		t.Errorf("%+v, %v", c.Addresses, err)
	}
}

func certificates(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := pki.Generate(dir, []string{"127.0.0.1"}, []string{"node"}, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRun(t *testing.T) {
	dir := certificates(t)
	portalDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(portalDir, "index.html"), []byte("the portal"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := app.Config{
		DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: filepath.Join(dir, "control-plane"),
		AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0", PortalDir: portalDir,
		// The tests are a development version, that asks nothing.
		UpdateCheck: true, Monitoring: true, MCP: true,
		SMTP: &alerts.Server{Host: "127.0.0.1", Port: "1", From: "soaig@example.com"},
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	addresses := make(chan net.Addr, 2)
	stopped := make(chan error, 1)
	go func() {
		stopped <- app.Run(ctx, config, logger, func(admin, sync net.Addr) { addresses <- admin; addresses <- sync })
	}()
	var admin, sync net.Addr
	select {
	case admin = <-addresses:
		sync = <-addresses
	case err := <-stopped:
		t.Fatal(err)
	}

	request, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+admin.String()+"/v1/workspaces/default/services", bytes.NewBufferString(`{"name":"s","host":"a.b"}`))
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Errorf("got %s", response.Status)
	}

	request, _ = http.NewRequestWithContext(ctx, http.MethodGet, "http://"+admin.String()+"/", nil)
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if string(page) != "the portal" {
		t.Errorf("got %s %s", response.Status, page)
	}

	request, _ = http.NewRequestWithContext(ctx, http.MethodGet, "http://"+admin.String()+"/v1/problems", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	problems, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if !strings.Contains(string(problems), `"monitoring":true`) {
		t.Errorf("got %s %s", response.Status, problems)
	}

	tlsConfig, err := pki.Gateway{Dir: filepath.Join(dir, "node")}.TLS()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(sync.String(), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	stream, err := syncpb.NewConfigSyncClient(conn).Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Hello{Hello: &syncpb.Hello{}}}); err != nil {
		t.Fatal(err)
	}
	for { // the snapshot with the service may be the second one
		message, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(message.GetSnapshot().GetBody()), "a.b") {
			break
		}
	}

	stop()
	select {
	case err := <-stopped:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(15 * time.Second):
		t.Error("an open stream prevents the shutdown")
	}
}

func TestRunWithoutTheFilesOfThePortal(t *testing.T) {
	for _, portalDir := range []string{"", t.TempDir()} {
		config := app.Config{
			DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: filepath.Join(certificates(t), "control-plane"),
			AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0", PortalDir: portalDir,
		}
		ctx, stop := context.WithCancel(t.Context())
		if err := app.Run(ctx, config, logger, func(_, _ net.Addr) { stop() }); err != nil {
			t.Error(err)
		}
	}
}

// An update imposes nothing: the log tells what to choose, and the portal what applies.
func TestSafeDefaultsOfANewInstallation(t *testing.T) {
	config, err := app.ConfigFromEnv(environment(map[string]string{
		"SOAIG_DATABASE_URL": testdb.New(t), "SOAIG_ADMIN_TOKEN": token, "SOAIG_TLS_DIR": filepath.Join(certificates(t), "control-plane"),
		"SOAIG_ADMIN_LISTEN": "127.0.0.1:0", "SOAIG_SYNC_LISTEN": "127.0.0.1:0", "SOAIG_UPDATE_CHECK": "off", "SOAIG_ADMIN_HSTS": "on",
	}))
	if err != nil {
		t.Fatal(err)
	}
	start := func() (settings, logs string) {
		var written bytes.Buffer
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		err := app.Run(ctx, config, slog.New(slog.NewTextHandler(&written, nil)), func(admin, _ net.Addr) {
			defer stop()
			settings = read(t, "http://"+admin.String()+"/v1/settings")
		})
		if err != nil {
			t.Error(err)
		}
		return settings, written.String()
	}
	const older, off = "older than some safe defaults", `"value":"off","default":"30","changed":true`
	if settings, logs := start(); strings.Contains(logs, older) || strings.Contains(settings, off) {
		t.Errorf("%s\n%s", settings, logs)
	}
	execute(t, config.DatabaseURL, "UPDATE installation SET safe_defaults = false")
	settings, logs := start()
	if !strings.Contains(logs, "settings=SOAIG_ADMIN_HTTPS_ONLY,SOAIG_AUDIT_RETENTION_DAYS,SOAIG_SESSION_IDLE_MINUTES\n") || !strings.Contains(settings, off) {
		t.Errorf("%s\n%s", settings, logs)
	}
	execute(t, config.DatabaseURL, "DROP TABLE installation")
	if err := app.Run(t.Context(), config, logger, nil); err == nil || !strings.Contains(err.Error(), "the age of the installation") {
		t.Error(err)
	}
}

func read(t *testing.T, url string) string {
	t.Helper()
	request, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Error(err)
		return ""
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	return string(body)
}

// A new version may refuse what a former one accepted: somebody has to correct it.
func TestRunWithAConfigurationThatIsRefused(t *testing.T) {
	config := app.Config{
		DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: filepath.Join(certificates(t), "control-plane"),
		AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0",
	}
	start := func() (string, error) {
		var logs bytes.Buffer
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		err := app.Run(ctx, config, slog.New(slog.NewTextHandler(&logs, nil)), func(_, _ net.Addr) { stop() })
		return logs.String(), err
	}
	const refused = "this version refuses the configuration"
	if logs, err := start(); err != nil || strings.Contains(logs, refused) {
		t.Fatalf("%v, %s", err, logs)
	}
	execute(t, config.DatabaseURL, `INSERT INTO entities (id, workspace, kind, name, spec)
		VALUES (gen_random_uuid(), 'default', 'route', 'a', '{"service":"none","paths":["/"]}')`)
	if logs, err := start(); err != nil || !strings.Contains(logs, refused) {
		t.Errorf("%v, %s", err, logs)
	}
	execute(t, config.DatabaseURL, "ALTER TABLE entities RENAME TO others")
	if _, err := start(); err == nil {
		t.Error("starts without its tables")
	}
}

func execute(t *testing.T, url, statement string) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(t.Context()) }()
	if _, err := conn.Exec(t.Context(), statement); err != nil {
		t.Fatal(err)
	}
}

// The agent of a pod and the control plane, with a cluster that is not a real one.
func TestPodsNeedNoCertificate(t *testing.T) {
	dir := certificates(t)
	cluster := testkube.New(t)
	cluster.Review("pod", `{"authenticated":true,"audiences":["soaig-control-plane"],"user":{
		"username":"system:serviceaccount:soaig:gateway","extra":{"authentication.kubernetes.io/pod-name":["gateway-x"]}}}`)
	config := app.Config{
		DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: filepath.Join(dir, "control-plane"),
		AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0",
		ServiceAccounts: []string{"soaig:gateway"}, KubernetesAPI: cluster.Server, AccountDir: cluster.AccountDir,
	}
	addresses := make(chan net.Addr, 2)
	go func() {
		_ = app.Run(t.Context(), config, logger, func(admin, sync net.Addr) { addresses <- admin; addresses <- sync })
	}()
	<-addresses
	sync := (<-addresses).String()

	anonymous, err := pki.AnonymousTLS(filepath.Join(dir, "node"))
	if err != nil {
		t.Fatal(err)
	}
	node, err := pki.Gateway{Dir: filepath.Join(dir, "node")}.TLS()
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		tls   *tls.Config
		token string
		want  codes.Code
	}{
		"a pod":                       {anonymous, "pod", codes.OK},
		"a gateway outside":           {node, "", codes.OK},
		"a token nobody knows":        {anonymous, "stranger", codes.Unauthenticated},
		"no certificate and no token": {anonymous, "", codes.Unauthenticated},
	} {
		err := firstSnapshot(t, sync, test.tls, test.token)
		for deadline := time.Now().Add(10 * time.Second); status.Code(err) == codes.Unavailable && time.Now().Before(deadline); {
			// The control plane has just started: like an agent, try again until it knows the clusters.
			time.Sleep(50 * time.Millisecond)
			err = firstSnapshot(t, sync, test.tls, test.token)
		}
		if status.Code(err) != test.want {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// The controller of the Ingress objects reaches its workspace alone, in HTTPS.
func TestControllerNeedsNoToken(t *testing.T) {
	dir := certificates(t)
	cluster := testkube.New(t)
	// Like the tokens of Kubernetes, it names its account.
	podToken := "a." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"system:serviceaccount:soaig:ingress"}`)) + ".token"
	cluster.Review(podToken, `{"authenticated":true,"audiences":["soaig-control-plane"],"user":{
		"username":"system:serviceaccount:soaig:ingress","extra":{"authentication.kubernetes.io/pod-name":["ingress-x"]}}}`)
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	_ = free.Close()
	config := app.Config{
		DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: filepath.Join(dir, "control-plane"),
		AdminListen: "127.0.0.1:0", AdminTLSListen: address, SyncListen: "127.0.0.1:0",
		Controllers: map[string]string{"soaig:ingress": "kubernetes"}, KubernetesAPI: cluster.Server, AccountDir: cluster.AccountDir,
	}
	// The second start finds the workspace of the first one.
	for range 2 {
		ctx, stop := context.WithCancel(t.Context())
		ready, stopped := make(chan struct{}), make(chan error, 1)
		go func() { stopped <- app.Run(ctx, config, logger, func(_, _ net.Addr) { close(ready) }) }()
		<-ready
		trust, err := pki.AnonymousTLS(filepath.Join(dir, "node"))
		if err != nil {
			t.Fatal(err)
		}
		client := http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trust.RootCAs, MinVersion: tls.VersionTLS12}}}
		for path, want := range map[string]int{"kubernetes": http.StatusOK, "default": http.StatusNotFound} {
			request, err := http.NewRequest("GET", "https://"+address+"/v1/workspaces/"+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer "+podToken)
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			if response.StatusCode != want {
				t.Errorf("%s: got %d", path, response.StatusCode)
			}
		}
		client.CloseIdleConnections()
		stop()
		if err := <-stopped; err != nil {
			t.Error(err)
		}
	}
}

// firstSnapshot connects like an agent and waits for the configuration.
func firstSnapshot(t *testing.T, address string, tlsConfig *tls.Config, podToken string) error {
	t.Helper()
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if podToken != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+podToken)
	}
	stream, err := syncpb.NewConfigSyncClient(conn).Connect(ctx)
	if err != nil {
		return err
	}
	// The answer to a refused connection comes with Recv.
	_ = stream.Send(&syncpb.AgentMessage{Message: &syncpb.AgentMessage_Hello{Hello: &syncpb.Hello{}}})
	_, err = stream.Recv()
	return err
}

func TestRunRefusesBadSettings(t *testing.T) {
	dir := filepath.Join(certificates(t), "control-plane")
	valid := app.Config{DatabaseURL: testdb.New(t), AdminToken: token, TLSDir: dir, AdminListen: "127.0.0.1:0", SyncListen: "127.0.0.1:0"}
	without := func(file string) string {
		copied := t.TempDir()
		if err := os.CopyFS(copied, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(copied, file)); err != nil {
			t.Fatal(err)
		}
		return copied
	}
	damaged := func(file string) string {
		copied := t.TempDir()
		if err := os.CopyFS(copied, os.DirFS(dir)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(copied, file), []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		return copied
	}
	account := testkube.New(t).AccountDir
	broken := t.TempDir()
	if err := os.MkdirAll(filepath.Join(broken, "x", "plugin.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*app.Config){
		"signing key":    func(c *app.Config) { c.TLSDir = without(pki.SigningFile) },
		"certificate":    func(c *app.Config) { c.TLSDir = without(pki.CertFile) },
		"revoked list":   func(c *app.Config) { c.TLSDir = damaged(pki.RevokedFile) },
		"encryption key": func(c *app.Config) { c.TLSDir = damaged(pki.EncryptionFile) },
		"database":       func(c *app.Config) { c.DatabaseURL = "postgres://a:b@127.0.0.1:1/c" },
		"admin listen":   func(c *app.Config) { c.AdminListen = "nowhere:x" },
		"HTTPS listen":   func(c *app.Config) { c.AdminTLSListen = "nowhere:x" },
		"workspace": func(c *app.Config) {
			c.Controllers = map[string]string{"a:b": strings.Repeat("\x00", 2)}
			c.AccountDir = account
		},
		"sync listen": func(c *app.Config) { c.SyncListen = "nowhere:x" },
		"pod account": func(c *app.Config) { c.ServiceAccounts = []string{"a:b"}; c.AccountDir = broken },
		"plugins":     func(c *app.Config) { c.PluginsDir = broken },
	} {
		config := valid
		change(&config)
		if err := app.Run(t.Context(), config, logger, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOIDCFromEnv(t *testing.T) {
	with := func(changes map[string]string) (app.Config, error) {
		values := map[string]string{
			"SOAIG_DATABASE_URL": "postgres://x", "SOAIG_ADMIN_TOKEN": token, "SOAIG_OIDC_ISSUER": "https://id.example.com",
			"SOAIG_OIDC_CLIENT_ID": "soaig", "SOAIG_OIDC_CLIENT_SECRET": "x", "SOAIG_PUBLIC_URL": "https://soaig.example.com/",
		}
		maps.Copy(values, changes)
		return app.ConfigFromEnv(environment(values))
	}
	c, err := with(nil)
	want := app.OIDCConfig{
		Issuer: "https://id.example.com", ClientID: "soaig", ClientSecret: "x", Name: "SSO", GroupsClaim: "groups",
	}
	if err != nil || c.OIDC == nil || *c.OIDC != want || c.PublicURL != "https://soaig.example.com" {
		t.Errorf("%+v, %v", c.OIDC, err)
	}
	if _, err := with(map[string]string{"SOAIG_PUBLIC_URL": "http://localhost:8001"}); err != nil {
		t.Error(err)
	}
	if c, err := with(map[string]string{"SOAIG_OIDC_ISSUER": ""}); err != nil || c.OIDC != nil || c.PublicURL == "" {
		t.Errorf("%+v, %v", c, err)
	}
	if _, err := with(map[string]string{"SOAIG_OIDC_ISSUER": "", "SOAIG_PUBLIC_URL": "http://soaig.example.com"}); err == nil {
		t.Error("links in clear are accepted")
	}
	for name, value := range map[string]string{
		"SOAIG_OIDC_CLIENT_ID": "", "SOAIG_OIDC_CLIENT_SECRET": "", "SOAIG_PUBLIC_URL": "", "SOAIG_OIDC_ISSUER": "http://id.example.com",
	} {
		if _, err := with(map[string]string{name: value}); err == nil {
			t.Errorf("%s=%q is accepted", name, value)
		}
	}
}
