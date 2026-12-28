package httpegress

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const java = `import java.net.URI;
import java.net.http.*;
public class Main {
  public static void main(String[] args) throws Exception {
    var req = HttpRequest.newBuilder(URI.create("https://api.example.com/java")).build();
    System.out.print(HttpClient.newHttpClient().send(req, HttpResponse.BodyHandlers.ofString()).body());
    var con = URI.create("https://api.example.com/url").toURL().openConnection();
    con.getInputStream().readAllBytes();
  }
}
`

// The Python that comes with macOS is built with a LibreSSL that does not read
// SSL_CERT_FILE, it is handed the file instead. The proxy variables count there
// all the same.
const python = `import os, ssl, urllib.request
ctx = ssl.create_default_context(cafile=os.environ["SSL_CERT_FILE"]) if "LibreSSL" in ssl.OPENSSL_VERSION else None
print(urllib.request.urlopen("https://api.example.com/urllib", context=ctx).read().decode(), end="")
`

// TestRuntimes runs real programs with nothing but the variables of Env.
func TestRuntimes(t *testing.T) {
	tests := []struct {
		name string
		// probe fails when this machine cannot run the test.
		probe []string
		args  []string
		paths []string
	}{
		{"node", []string{"node", "-e", `const [a, b] = process.versions.node.split(".").map(Number); process.exit(a >= 24 || a === 22 && b >= 21 ? 0 : 1)`},
			[]string{"node", "-e", `fetch("https://api.example.com/fetch").then(r => r.text()).then(t => { process.stdout.write(t); require("https").get("https://api.example.com/https", r => r.resume()) })`},
			[]string{"/fetch", "/https"}},
		{"python", []string{"python3", "-c", "pass"},
			[]string{"python3", "-I", "-c", python},
			[]string{"/urllib"}},
		{"curl", []string{"curl", "--version"},
			[]string{"curl", "-sS", "https://api.example.com/curl"}, []string{"/curl"}},
		{"java", []string{"java", "-version"}, []string{"java", "Main.java"}, []string{"/java", "/url"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "curl" && runtime.GOOS == "windows" {
				t.Skip("the curl of Windows only trusts the certificates of the system")
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := exec.CommandContext(ctx, tt.probe[0], tt.probe[1:]...).Run(); err != nil {
				t.Skipf("%s cannot be tested here: %v", tt.name, err)
			}
			f := start(t, &Proxy{Transport: upstream(t, echoPath)})
			dir := t.TempDir()
			bundle, store := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "trust.jks")
			if err := f.p.CA.WriteBundle(bundle); err != nil {
				t.Skip(err)
			}
			if err := f.p.CA.WriteTruststore(store); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "Main.java"), []byte(java), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, tt.args[0], tt.args[1:]...)
			cmd.Dir = dir
			// Only what is needed to start, so that the machine's own proxy and
			// certificate settings play no part.
			cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "SystemRoot=" + os.Getenv("SystemRoot")},
				Env(bundle, store, f.forward)...)
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), tt.paths[0]) {
				t.Fatalf("%v: %s", err, out)
			}
			var got []string
			for _, c := range f.seen() {
				got = append(got, strings.TrimPrefix(c.URL, api))
			}
			if strings.Join(got, " ") != strings.Join(tt.paths, " ") {
				t.Errorf("seen %v, want %v\n%s", got, tt.paths, out)
			}
		})
	}
}
