// Package adminapi serves the REST API described in api/openapi.yaml. It is the
// only way to change the configuration.
package adminapi

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/acmeserver"
	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/portal"
	"github.com/soaig-org/soaig-core/controlplane/releases"
	"github.com/soaig-org/soaig-core/controlplane/siem"
	"github.com/soaig-org/soaig-core/controlplane/status"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/settings"
)

// Store is what the API needs from the database.
type Store interface {
	Ping(context.Context) error
	Catalog(context.Context) (*config.Catalog, error)
	InstalledPlugins(context.Context) ([]store.InstalledPlugin, error)
	MissingPlugins(context.Context) (map[string][]string, error)
	InstallPlugin(context.Context, store.InstalledPlugin, config.PluginFiles, []store.PluginPackage) (store.InstalledPlugin, error)
	UploadPlugin(context.Context, store.Upload) (store.InstalledPlugin, error)
	ShareUploadedPlugin(ctx context.Context, name string, workspaces []string) (store.InstalledPlugin, error)
	UninstallPlugin(ctx context.Context, name string) error
	Workspaces(context.Context) ([]store.Workspace, error)
	Workspace(context.Context, string) (store.Workspace, error)
	CreateWorkspace(ctx context.Context, name string, settings store.Settings) (store.Workspace, error)
	UpdateWorkspace(ctx context.Context, name string, change func(*store.Settings)) (store.Workspace, error)
	DeleteWorkspace(context.Context, string) error
	List(ctx context.Context, workspace string, kind config.Kind, after string, limit int) ([]config.Entity, error)
	Provided(ctx context.Context, workspace string) ([]config.Entity, error)
	Get(ctx context.Context, workspace string, kind config.Kind, ref string) (config.Entity, error)
	Create(context.Context, config.Entity) (config.Entity, error)
	Put(context.Context, config.Entity) (config.Entity, error)
	Delete(ctx context.Context, workspace string, kind config.Kind, name string) error
	Apply(ctx context.Context, d *config.Declaration, dryRun bool) ([]config.Change, error)
	LatestSnapshot(context.Context) (store.Snapshot, error)
	DataPlanes(context.Context) ([]store.DataPlane, error)
	GatewaySettings(context.Context) ([]store.GatewaySettings, error)
	Activities(context.Context) ([]store.Report, error)
	Findings(context.Context) ([]store.Report, error)
	TokenBudgets(context.Context) ([]store.Report, error)
	Bans(context.Context) ([]store.Report, error)
	LiftedBans(context.Context) ([]config.SnapshotLiftedBan, error)
	LiftBan(ctx context.Context, workspace, address string) error
	Countries(context.Context) ([]store.Report, error)
	KeepWatch(context.Context, store.Watch) error
	LiveRequests(ctx context.Context, after int64) ([]store.LiveBatch, error)
	LastLiveRequests(context.Context) (int64, error)
	FileCertificates(context.Context) ([]store.Report, error)
	Costs(ctx context.Context, month, workspace string) ([]store.Cost, error)
	CostBudgets(ctx context.Context, month, cluster string) ([]store.CostBudget, error)
	CostMonths(context.Context) ([]store.CostMonth, error)

	Clusters(context.Context) ([]store.Cluster, error)
	Cluster(ctx context.Context, name string) (store.Cluster, error)
	PutCluster(ctx context.Context, name string, document config.SnapshotCluster) (store.Cluster, error)
	DeleteCluster(ctx context.Context, name string) error

	JoinTokens(context.Context) ([]store.JoinToken, error)
	CreateJoinToken(ctx context.Context, hash string, wanted store.JoinToken) (store.JoinToken, error)
	DeleteJoinToken(ctx context.Context, name string) error
	RemoveDataPlane(ctx context.Context, name string) error

	Authenticate(ctx context.Context, hash string, idle time.Duration) (store.Caller, error)
	OpenSession(ctx context.Context, user, hash string, expiresAt time.Time) error
	CloseSession(ctx context.Context, hash string) error
	Tokens(ctx context.Context, user string) ([]store.Token, error)
	CreateToken(ctx context.Context, user, hash string, wanted store.Token) (store.Token, error)
	DeleteToken(ctx context.Context, user, name string) error

	SecondFactor(context.Context) (store.SecondFactor, error)
	PutSecondFactor(ctx context.Context, methods []store.Factor, keptSession string) error
	UserFactors(ctx context.Context, user string) (store.UserFactors, error)
	OpenChallenge(context.Context, store.Challenge) error
	AnswerChallenge(context.Context, store.Answer, store.Session) (store.Answered, error)
	ReplaceAuthenticator(ctx context.Context, user string, answer store.Answer) (recovery []string, err error)
	ResetAuthenticator(ctx context.Context, name string) error

	Users(ctx context.Context, after string, limit int) ([]store.User, error)
	User(ctx context.Context, name string) (store.User, error)
	Credentials(ctx context.Context, login string) (store.Credentials, error)
	CreateUser(ctx context.Context, name string, profile store.Profile, rights store.Rights, passwordHash string) (store.User, error)
	UpdateUser(ctx context.Context, name string, profile store.ProfileUpdate, rights store.Rights, passwordHash string) (store.User, error)
	ChangePassword(ctx context.Context, name, passwordHash, session string) error
	RenewPasswordHash(ctx context.Context, former store.Credentials, passwordHash string) error
	HasUsers(context.Context) (bool, error)
	AdminLinkWorks(ctx context.Context, hash string) (bool, error)
	RevokeAdminLink(ctx context.Context, hash string) error
	UseAdminLink(ctx context.Context, hash, name, passwordHash string) error
	DeleteUser(ctx context.Context, name string) error

	AcceptExternalUser(context.Context, store.ExternalUser, store.SignInCode) error
	RedeemCode(ctx context.Context, hash, challenge, sessionHash string, expiresAt time.Time) (string, error)
	Groups(context.Context) ([]store.Group, error)
	Group(ctx context.Context, name string) (store.Group, error)
	PutGroup(ctx context.Context, name string, rights store.Rights) (store.Group, error)
	DeleteGroup(ctx context.Context, name string) error

	Audit(context.Context, store.AuditFilter) ([]store.AuditEntry, error)

	KeepsCertificates() bool
	ServedHosts(ctx context.Context, workspace string) ([]string, error)
	Certificates(ctx context.Context, workspace string) ([]store.Certificate, error)
	PutCertificate(ctx context.Context, workspace, name string, given store.NewCertificate) (store.Certificate, error)
	DeleteCertificate(ctx context.Context, workspace, name string) error
	AutomaticCertificates(ctx context.Context, workspace string) ([]store.AutomaticCertificate, error)
	HostCertificates(context.Context) ([]store.HostCertificate, error)

	ClientAuthority(ctx context.Context, workspace string) (*store.ClientAuthority, error)
	CreateClientAuthority(ctx context.Context, workspace string, replace bool) (store.ClientAuthority, error)
	DeleteClientAuthority(ctx context.Context, workspace string) error
	ClientCertificates(ctx context.Context, workspace string) ([]store.ClientCertificate, error)
	IssueClientCertificate(ctx context.Context, workspace string, wanted store.WantedClientCertificate) (store.ClientCertificate, string, error)
	RevokeClientCertificate(ctx context.Context, workspace, serial string) error

	ServerAuthorities(ctx context.Context, workspace string) (store.ServerAuthorities, error)
	CreateServerAuthority(ctx context.Context, workspace string, replace bool) (store.ServerAuthority, error)
	RemoveFormerServerAuthority(ctx context.Context, workspace string) error
	DeleteServerAuthority(ctx context.Context, workspace string) error
	ServerCertificates(ctx context.Context, workspace string) ([]store.ServerCertificate, error)
	IssueServerCertificate(ctx context.Context, workspace string, wanted store.WantedServerCertificate) (store.ServerCertificate, string, error)
	RevokeServerCertificate(ctx context.Context, workspace, serial string) error

	acmeserver.Store
	ServerRenewals(ctx context.Context, workspace string) ([]store.ServerRenewal, error)
	CreateServerRenewal(ctx context.Context, workspace, service string) (store.ServerRenewal, []byte, error)
	DeleteServerRenewal(ctx context.Context, workspace, service string) error

	Problems(ctx context.Context, closed bool) ([]store.Problem, error)
	ProblemEvents(ctx context.Context, closed bool, after int64, since time.Time, limit int) ([]store.ProblemEvent, error)
	LastProblemEvent(context.Context) (int64, error)

	Alerts(ctx context.Context, workspace string) (store.Alerts, error)
	PutAlerts(ctx context.Context, wanted store.Alerts, welcome *store.Email) error

	SignUp(context.Context) (store.SignUp, error)
	PutSignUp(context.Context, store.SignUp) error
	RequestSignUp(ctx context.Context, hash string, link, known store.Email) error
	SignUpRequested(ctx context.Context, hash string) (bool, error)
	AcceptSignUp(ctx context.Context, hash, name string, profile store.Profile, passwordHash string) error
	RequestExternalSignUp(context.Context, store.ExternalUser, store.SignInCode) error
	AcceptExternalSignUp(ctx context.Context, hash, challenge, workspace string) (user string, err error)

	status.Store
	StatusPage(ctx context.Context, workspace string) (store.StatusPage, error)
	PutStatusPage(context.Context, store.StatusPage) (store.StatusPage, error)
	DeleteStatusPage(ctx context.Context, workspace string) error
}

// Options configures the API.
type Options struct {
	Store Store
	// Version of this control plane, that the gateways should run too.
	Version string
	// NewerRelease returns nil when this version is the last one, as far as is known.
	NewerRelease func() *releases.Release
	// Marketplace is empty when no plugin can be installed.
	Marketplace marketplace.Source
	// MarketplaceKeys are the ones whose packages may be installed.
	MarketplaceKeys marketplace.Keys
	// Settings are the active ones of this control plane, without its secrets.
	Settings []settings.Setting
	// Token opens everything, without a user. Without it, only users come in.
	Token   string
	OpenAPI []byte
	// Schemas holds the files that OpenAPI refers to, in schemas/.
	Schemas fs.FS
	// Portal serves the admin portal under portal.Path, if any.
	Portal http.Handler
	// PortalAddress is where people open it, for the links in the emails. Empty when it is not known.
	PortalAddress string
	// Addresses limits who may reach all of the above.
	Addresses Addresses
	// SessionDuration is 12 hours by default.
	SessionDuration time.Duration
	// IdleTimeout ends the sessions that nobody uses. Zero keeps them until their end.
	IdleTimeout time.Duration
	// HSTS tells the browsers to never come back in HTTP.
	HSTS bool
	// HTTPSOnly refuses the browsers of other machines that come in HTTP.
	HTTPSOnly bool
	// SingleSignOn is nil when people only sign in with a password.
	SingleSignOn *SingleSignOn
	// CertificateAuthority is the address of the one that signs the automatic certificates.
	CertificateAuthority string
	// Certificate reads the one that the gateways check. Only the monitoring needs it.
	Certificate func() (*x509.Certificate, error)
	// NewJoinToken draws a token that lets a gateway join.
	NewJoinToken func() (string, error)
	// Pods recognizes the pods that act as a Kubernetes account. Nil outside Kubernetes.
	Pods PodVerifier
	// Controllers gives the workspace that each of these accounts manages, by "namespace:name".
	Controllers map[string]string
	// Monitoring is true when something looks for problems.
	Monitoring bool
	// Signals receives what only the control plane sees. Nil without monitoring.
	Signals *monitoring.Signals
	// SignIns receives who signs in, for a SIEM. Nil without one.
	SignIns *siem.SignIns
	// Emails is true when a server sends the emails.
	Emails bool
	// MCP opens the monitoring to agents.
	MCP    bool
	Logger *slog.Logger
	Now    func() time.Time
}

type server struct {
	Options
	tokenHash [32]byte
	attempts  *attempts
	// reviews counts, by address, the tokens that Kubernetes refused.
	reviews *attempts
}

type route struct {
	pattern string
	access  access
	handle  handlerFunc
}

// routes lists the operations that need a caller, with who may use them.
func (s *server) routes() []route {
	return slices.Concat(s.sessionRoutes(), s.accountRoutes(), s.fleetRoutes(), s.pluginRoutes(), s.workspaceRoutes(), s.alertRoutes(), s.statusRoutes())
}

func (s *server) sessionRoutes() []route {
	return []route{
		{"PUT /v1/session", signedIn, s.keepInCookie},
		{"DELETE /v1/session", signedIn, s.closeSession},
		{"GET /v1/me", signedIn, s.getMe},
	}
}

func (s *server) accountRoutes() []route {
	return []route{
		{"PUT /v1/me/password", localUser, s.changePassword},
		{"POST /v1/me/authenticator", localSession, s.beginAuthenticator},
		{"PUT /v1/me/authenticator", localSession, s.finishAuthenticator},
		{"GET /v1/me/tokens", localUser, s.listTokens},
		{"POST /v1/me/tokens", localUser, s.createToken},
		{"DELETE /v1/me/tokens/{name}", localUser, s.deleteToken},

		{"GET /v1/users", administrator, s.listUsers},
		{"POST /v1/users", administrator, s.createUser},
		{"GET /v1/users/{name}", administrator, s.getUser},
		{"PUT /v1/users/{name}", administrator, s.updateUser},
		{"DELETE /v1/users/{name}", administrator, s.deleteUser},
		{"DELETE /v1/users/{name}/authenticator", administrator, s.resetAuthenticator},
		{"GET /v1/second-factor", administrator, s.getSecondFactor},
		{"PUT /v1/second-factor", administrator, s.putSecondFactor},
		{"GET /v1/groups", administrator, s.listGroups},
		{"GET /v1/groups/{name}", administrator, s.getGroup},
		{"PUT /v1/groups/{name}", administrator, s.putGroup},
		{"DELETE /v1/groups/{name}", administrator, s.deleteGroup},
		{"GET /v1/sign-up", administrator, s.getSignUp},
		{"PUT /v1/sign-up", administrator, s.putSignUp},
	}
}

func (s *server) fleetRoutes() []route {
	return []route{
		// These only show what the caller may read.
		{"GET /v1/clusters", signedIn, s.listClusters},
		{"GET /v1/clusters/{name}", signedIn, s.getCluster},
		{"PUT /v1/clusters/{name}", administrator, s.putCluster},
		{"DELETE /v1/clusters/{name}", administrator, s.deleteCluster},
		{"GET /v1/data-planes", signedIn, s.listDataPlanes},
		{"DELETE /v1/data-planes/{name}", administrator, s.removeDataPlane},
		{"GET /v1/join-tokens", administrator, s.listJoinTokens},
		{"POST /v1/join-tokens", administrator, s.createJoinToken},
		{"DELETE /v1/join-tokens/{name}", administrator, s.deleteJoinToken},
		{"GET /v1/activity", signedIn, s.getActivity},
		{"GET /v1/findings", signedIn, s.getFindings},
		{"GET /v1/token-budgets", signedIn, s.listTokenBudgets},
		{"GET /v1/bans", signedIn, s.listBans},
		{"GET /v1/traffic/countries", signedIn, s.listCountries},
		{"GET /v1/traffic/requests", signedIn, s.listLiveRequests},
		{"GET /v1/costs", signedIn, s.getCosts},
		{"GET /v1/cost-budgets", signedIn, s.listCostBudgets},
		{"GET /v1/audit", signedIn, s.listChanges},
		{"GET /v1/problems", signedIn, s.listProblems},
		{"GET /v1/settings", administrator, s.getSettings},

		{"GET /metrics", signedIn, s.getMetrics},
		{"GET /v1/snapshot", signedIn, s.getSnapshot},
		{"POST /v1/mcp/tools", signedIn, s.convertOpenAPI},
		{"POST /v1/filters/preview", signedIn, s.tryFilter},
	}
}

func (s *server) pluginRoutes() []route {
	return []route{
		{"GET /v1/plugins", signedIn, s.listPlugins},
		{"GET /v1/marketplace", signedIn, s.listMarketplace},
		{"GET /v1/installed-plugins", signedIn, s.listInstalledPlugins},
		{"POST /v1/installed-plugins", administrator, s.uploadPlugin},
		{"PUT /v1/installed-plugins/{name}", administrator, s.installPlugin},
		{"PUT /v1/installed-plugins/{name}/workspaces", administrator, s.sharePlugin},
		{"DELETE /v1/installed-plugins/{name}", administrator, s.uninstallPlugin},
	}
}

func (s *server) workspaceRoutes() []route {
	return []route{
		{"GET /v1/workspaces", signedIn, s.listWorkspaces},
		{"POST /v1/workspaces", administrator, s.createWorkspace},
		{"GET /v1/workspaces/{workspace}", viewer, s.getWorkspace},
		{"PUT /v1/workspaces/{workspace}", administrator, s.putWorkspace},
		{"DELETE /v1/workspaces/{workspace}", administrator, s.deleteWorkspace},

		{"GET /v1/workspaces/{workspace}/certificates", viewer, s.listCertificates},
		{"PUT /v1/workspaces/{workspace}/certificates/{name}", certifier, s.putCertificate},
		{"DELETE /v1/workspaces/{workspace}/certificates/{name}", certifier, s.deleteCertificate},

		{"POST /v1/workspaces/{workspace}/client-authority", administrator, s.createClientAuthority},
		{"DELETE /v1/workspaces/{workspace}/client-authority", administrator, s.deleteClientAuthority},
		{"GET /v1/workspaces/{workspace}/client-certificates", viewer, s.listClientCertificates},
		{"POST /v1/workspaces/{workspace}/client-certificates", editor, s.createClientCertificate},
		{"DELETE /v1/workspaces/{workspace}/client-certificates/{serial}", editor, s.revokeClientCertificate},
		{"POST /v1/workspaces/{workspace}/server-authority", administrator, s.createServerAuthority},
		{"DELETE /v1/workspaces/{workspace}/server-authority", administrator, s.deleteServerAuthority},
		{"DELETE /v1/workspaces/{workspace}/server-authority/former", administrator, s.removeFormerServerAuthority},
		{"GET /v1/workspaces/{workspace}/server-certificates", viewer, s.listServerCertificates},
		{"POST /v1/workspaces/{workspace}/server-certificates", editor, s.createServerCertificate},
		{"DELETE /v1/workspaces/{workspace}/server-certificates/{serial}", editor, s.revokeServerCertificate},
		{"POST /v1/workspaces/{workspace}/server-renewals", editor, s.createServerRenewal},
		{"DELETE /v1/workspaces/{workspace}/server-renewals/{service}", editor, s.deleteServerRenewal},

		{"PUT /v1/workspaces/{workspace}/config", editor, s.applyConfig},
		{"GET /v1/workspaces/{workspace}/provided", viewer, s.listProvided},
		{"DELETE /v1/workspaces/{workspace}/bans/{address}", editor, s.liftBan},
		{"GET /v1/workspaces/{workspace}/{collection}", viewer, s.listEntities},
		{"POST /v1/workspaces/{workspace}/{collection}", editor, s.createEntity},
		{"GET /v1/workspaces/{workspace}/{collection}/{name}", viewer, s.getEntity},
		{"PUT /v1/workspaces/{workspace}/{collection}/{name}", editor, s.putEntity},
		{"DELETE /v1/workspaces/{workspace}/{collection}/{name}", editor, s.deleteEntity},
	}
}

// New returns the HTTP handler of the API.
func New(options Options) http.Handler {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.SessionDuration == 0 {
		options.SessionDuration = defaultSessionDuration
	}
	s := &server{Options: options, tokenHash: sha256.Sum256([]byte(options.Token)), attempts: newAttempts(), reviews: newAttempts()}

	api := http.NewServeMux()
	for _, route := range s.routes() {
		api.Handle(route.pattern, s.handler(allow(route.access, route.handle)))
	}

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	root.Handle("GET /readyz", s.handler(s.ready))
	root.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(options.OpenAPI)
	})
	root.Handle("GET /schemas/", http.FileServerFS(options.Schemas))
	root.Handle("POST /v1/session", s.handler(s.openSession))
	root.Handle("POST "+adminLinkPath, s.handler(s.useAdminLink))
	root.Handle("POST /v1/session/second-factor", s.handler(s.answerChallenge))
	root.Handle("GET /v1/session/methods", s.handler(s.listMethods))
	root.Handle("GET /v1/session/oidc", s.handler(s.beginSignIn))
	root.Handle("GET /v1/session/oidc/callback", s.handler(s.finishSignIn))
	root.Handle("POST /v1/sign-up/requests", s.handler(s.requestSignUp))
	root.Handle("POST /v1/sign-up/accounts", s.handler(s.acceptSignUp))
	root.Handle("/v1/", s.authenticate(api))
	root.Handle("GET /metrics", s.authenticate(api))
	root.Handle(acmeserver.Path, acmeserver.New(options.Store, options.Logger))
	if options.MCP {
		api.Handle("POST "+mcpPath, s.handler(allow(user, s.agentServer().Serve)))
		root.Handle(mcpPath, s.authenticate(api))
	}
	if options.Monitoring {
		root.Handle("GET "+status.Path, status.New(options.Store, options.Now, options.Logger))
	}
	if options.Portal != nil {
		root.Handle("GET "+portal.Path, options.Portal)
		root.Handle("GET /{$}", http.RedirectHandler(portal.Path, http.StatusFound))
	}
	root.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		replyError(w, notFound("There is nothing here."))
	})
	return s.log(s.restrict(s.refuseClear(root)))
}
