package httpegress

import (
	"net"
	"net/url"
	"strings"
)

const (
	noProxy = "localhost,127.0.0.1,::1"
	// trustPassword protects nothing, the truststore holds public certificates.
	trustPassword = "changeit"
)

// Env returns the variables that make common runtimes use the proxy and trust
// its certificate. certFile is the file written by WriteBundle, javaTruststore
// the one written by WriteTruststore. Both may be empty. Calls to the hosts in
// direct do not go through the proxy: the local addresses of the targets.
//
// What honours them:
//   - Go: the proxy variables. SSL_CERT_FILE on Linux and BSD only. On macOS and
//     Windows it uses the trust store of the system, so a Go service sees HTTPS
//     there only if it runs in a Linux container, if the CA is added to the
//     system store by hand, or if the dependency is given the local address of
//     its target instead.
//   - Node: the proxy variables from 22.21 and 24.0, through NODE_USE_ENV_PROXY.
//     Older versions need the local address. NODE_EXTRA_CA_CERTS is read at start.
//   - Python: urllib and requests read the proxy variables, urllib trusts
//     SSL_CERT_FILE, requests REQUESTS_CA_BUNDLE. The /usr/bin/python3 of macOS
//     ignores SSL_CERT_FILE, urllib does not trust the CA there.
//   - curl, the command: the proxy variables (http_proxy in lower case only) and
//     CURL_CA_BUNDLE. The curl extension of PHP ignores the latter.
//   - Java: system properties, which JAVA_TOOL_OPTIONS passes in. HttpURLConnection
//     and java.net.http follow them, many libraries with their own client do not.
func Env(certFile, javaTruststore, proxyURL string, direct ...string) []string {
	bypass := strings.Join(append([]string{noProxy}, direct...), ",")
	env := []string{
		"HTTP_PROXY=" + proxyURL, "http_proxy=" + proxyURL,
		"HTTPS_PROXY=" + proxyURL, "https_proxy=" + proxyURL,
		"NO_PROXY=" + bypass, "no_proxy=" + bypass,
		"NODE_USE_ENV_PROXY=1",
	}
	if certFile != "" {
		for _, name := range []string{"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE"} {
			env = append(env, name+"="+certFile)
		}
	}
	var java []string
	if u, err := url.Parse(proxyURL); err == nil && u.Hostname() != "" {
		port := u.Port()
		if port == "" {
			port = defaultPort(u.Scheme)
		}
		host := u.Hostname()
		if strings.Contains(host, ":") {
			host = strings.TrimSuffix(net.JoinHostPort(host, ""), ":")
		}
		for _, scheme := range []string{"http", "https"} {
			java = append(java, "-D"+scheme+".proxyHost="+host, "-D"+scheme+".proxyPort="+port)
		}
		java = append(java, "-Dhttp.nonProxyHosts="+strings.Join(append([]string{"localhost|127.*|[::1]"}, direct...), "|"))
	}
	if javaTruststore != "" {
		java = append(java, `-Djavax.net.ssl.trustStore="`+javaTruststore+`"`,
			"-Djavax.net.ssl.trustStoreType=JKS", "-Djavax.net.ssl.trustStorePassword="+trustPassword)
	}
	if len(java) > 0 {
		env = append(env, "JAVA_TOOL_OPTIONS="+strings.Join(java, " "))
	}
	return env
}
