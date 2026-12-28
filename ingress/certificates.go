package ingress

import (
	"context"
	"crypto/tls"
	"errors"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/internal/certificates"
)

// certificate is what a secret of the cluster holds, or the problem that people must solve.
type certificate struct {
	chain, key []byte
	parsed     *certificates.Certificate
	problem    string
}

// readSecrets returns the certificates of the plan. A secret that Kubernetes did not give is
// absent.
func (c *Controller) readSecrets(ctx context.Context, wanted *plan) (map[secret]certificate, error) {
	held := map[secret]certificate{}
	var failures []error
	for source := range wanted.secrets {
		files, err := c.Kubernetes.SecretIn(ctx, source.namespace, source.name)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		held[source] = parseCertificate(files["tls.crt"], files["tls.key"])
	}
	return held, errors.Join(failures...)
}

func parseCertificate(chain, key []byte) certificate {
	if len(chain) == 0 || len(key) == 0 {
		return certificate{problem: "the secret does not exist, or has no tls.crt and tls.key"}
	}
	parsed, err := certificates.Parse(string(chain))
	if err == nil {
		_, err = tls.X509KeyPair(chain, key)
	}
	if err != nil {
		return certificate{problem: err.Error()}
	}
	return certificate{chain: chain, key: key, parsed: parsed}
}

// namingPath is the only one that the routes of nameHosts take from the others.
const namingPath = "/.well-known/soaig-certificate"

// nameHosts makes a disabled route that names the hosts of each certificate of a Gateway.
// A listener shows its certificate for all of them, even where no route answers, and the
// control plane only uses one for the hosts that the workspace names. As for any route, it
// refuses the host of another workspace.
func (p *plan) nameHosts(held map[secret]certificate) {
	for source, found := range held {
		if found.problem != "" || !slices.ContainsFunc(p.secrets[source], isGateway) {
			continue
		}
		hosts := slices.DeleteFunc(found.parsed.Describe().Names, func(name string) bool { return name == "*" })
		slices.Sort(hosts)
		hosts = slices.Compact(hosts)
		if len(hosts) == 0 {
			continue
		}
		name := shorten(pluginPrefix+source.certificate(), source.certificate())
		off := false
		p.services[nowhere] = nowhereService
		p.routes[name] = route{Name: name, Enabled: &off, Service: nowhere, Hosts: hosts, Paths: []string{namingPath}, PathType: "exact"}
		p.owners[name] = "Secret " + source.namespace + "/" + source.name
	}
}

func isGateway(owner string) bool { return strings.HasPrefix(owner, "Gateway ") }

// giveCertificates sends the certificates that changed, and removes the ones that no
// object names any more.
func (c *Controller) giveCertificates(ctx context.Context, wanted *plan, held map[secret]certificate) error {
	given, err := c.Admin.certificates(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for source, users := range wanted.secrets {
		name := source.certificate()
		if found, read := held[source]; read {
			problem, err := c.giveCertificate(ctx, name, found, given[name])
			failures = append(failures, err)
			if found.problem != "" {
				wanted.unusable[source] = found.problem
			} else if problem != "" {
				wanted.refused[source] = problem
			}
			wanted.warnUsers(users, source, problem)
		}
		delete(given, name)
	}
	for name := range given {
		failures = append(failures, c.Admin.deleteCertificate(ctx, name))
	}
	return errors.Join(failures...)
}

// giveCertificate returns the problem that people must solve, or the error of a failure.
func (c *Controller) giveCertificate(ctx context.Context, name string, found certificate, given givenCertificate) (string, error) {
	if found.problem != "" {
		return found.problem, nil
	}
	if found.parsed.Describe().Fingerprint == given.fingerprint {
		if !given.used { // the hosts of the workspace changed since
			return "names no host of the workspace", nil
		}
		return "", nil
	}
	err := c.Admin.putCertificate(ctx, name, found.chain, found.key)
	if problems := problemsOf(err); len(problems) > 0 {
		return problems[0].Message, nil
	}
	return "", err
}

func (p *plan) warnUsers(users []string, source secret, problem string) {
	if problem == "" {
		return
	}
	for _, user := range users {
		p.warn(user, "The certificate of the secret %s is not used: %s.", source.name, problem)
	}
}
