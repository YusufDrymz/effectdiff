package database

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/YusufDrymz/effectdiff/internal/compose"
	"github.com/YusufDrymz/effectdiff/internal/docker"
)

// ErrStatementsOnly means the server of a compose copy cannot report the rows
// that change. It is still running and usable.
var ErrStatementsOnly = errors.New("this server cannot report the rows that change")

// inCopy finds the container and the address of a database in a compose copy.
func (s Spec) inCopy(ctx context.Context, project *compose.Project, port int) (container, addr string, env map[string]string, err error) {
	name := s.Dependency.Compose
	svc, ok := project.Service(name)
	if !ok {
		var names []string
		for _, other := range project.Services() {
			names = append(names, other.Name)
		}
		return "", "", nil, fmt.Errorf("%s: there is no service %q in the compose file, it has %s", s.Key, name, strings.Join(names, ", "))
	}
	if addr = svc.Ports[port]; addr == "" {
		return "", "", nil, fmt.Errorf("%s: service %s has no port %d, is it the right one and still running?", s.Key, name, port)
	}
	out, err := docker.Run(ctx, "ps", "-q",
		"--filter", "label="+docker.RunLabel+"="+s.RunID,
		"--filter", "label=com.docker.compose.project="+project.Name,
		"--filter", "label=com.docker.compose.service="+name,
		"--filter", "label=com.docker.compose.container-number=1")
	if err != nil {
		return "", "", nil, err
	}
	if container = strings.TrimSpace(out); container == "" {
		return "", "", nil, fmt.Errorf("%s: the container of service %s is not running", s.Key, name)
	}
	for _, v := range []string{"POSTGRES_PASSWORD_FILE", "MYSQL_PASSWORD_FILE", "MYSQL_ROOT_PASSWORD_FILE", "MARIADB_PASSWORD_FILE", "MARIADB_ROOT_PASSWORD_FILE"} {
		if svc.Env[v] != "" {
			return "", "", nil, fmt.Errorf("%s: %s is not supported, set the password of service %s in its environment", s.Key, v, name)
		}
	}
	return container, addr, svc.Env, nil
}

// first returns the first variable that is set, or the last argument.
func first(env map[string]string, fallback string, names ...string) string {
	for _, name := range names {
		if env[name] != "" {
			return env[name]
		}
	}
	return fallback
}

// PostgresFromCompose uses the server of a compose copy, with the user and the
// database its image was told to create.
func PostgresFromCompose(ctx context.Context, spec Spec, project *compose.Project) (*Postgres, error) {
	container, addr, env, err := spec.inCopy(ctx, project, pgPort)
	if err != nil {
		return nil, err
	}
	p := &Postgres{spec: spec, container: container, addr: addr, copied: true}
	p.user = first(env, user, "POSTGRES_USER")
	p.password = env["POSTGRES_PASSWORD"]
	p.database = first(env, p.user, "POSTGRES_DB")
	return p, p.wait(ctx)
}

// LogRows gives the server of a copy wal_level=logical, which WatchRows needs.
// That takes a restart, after which Addr has another port. An error that is
// ErrStatementsOnly leaves the server as it was.
func (p *Postgres) LogRows(ctx context.Context) error {
	no := func(format string, args ...any) error {
		return fmt.Errorf("%s: %w: %s", p.spec.Key, ErrStatementsOnly, fmt.Sprintf(format, args...))
	}
	level, err := p.query(ctx, "SHOW wal_level")
	if err != nil || level == "logical" {
		return err
	}
	// A restart would empty a data directory in memory.
	if fs, err := docker.Run(ctx, "exec", p.container, "sh", "-c", `stat -f -c %T "$PGDATA"`); err != nil || strings.TrimSpace(fs) == "tmpfs" {
		return no("its data is not on a disk that survives a restart")
	}
	if senders, err := p.query(ctx, "SHOW max_wal_senders"); err != nil || senders == "0" {
		return no("max_wal_senders is 0")
	}
	if _, err := p.query(ctx, "ALTER SYSTEM SET wal_level = 'logical'"); err != nil {
		return no("%v", err)
	}
	if _, err := docker.Run(ctx, "restart", p.container); err != nil {
		return err
	}
	if p.addr, err = docker.Address(ctx, p.container, pgPort); err != nil {
		return p.failed(ctx, "did not start again with wal_level=logical")
	}
	if err := p.wait(ctx); err != nil {
		return err
	}
	if level, err = p.query(ctx, "SHOW wal_level"); err != nil {
		return err
	}
	if level != "logical" {
		return no("its command sets wal_level=%s", level)
	}
	return nil
}

func (p *Postgres) query(ctx context.Context, statement string) (string, error) {
	out, err := docker.Run(ctx, "exec", p.container, "psql", "-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1",
		"-h", "/var/run/postgresql", "-U", p.user, "-d", p.database, "-c", statement)
	return strings.TrimSpace(out), p.psqlError(ctx, p.spec.Key, err)
}

// MySQLFromCompose uses the server of a compose copy. Without a user of its own
// the service logs in as root.
func MySQLFromCompose(ctx context.Context, spec Spec, project *compose.Project) (*MySQL, error) {
	container, addr, env, err := spec.inCopy(ctx, project, mysqlPort)
	if err != nil {
		return nil, err
	}
	m := &MySQL{spec: spec, container: container, addr: addr}
	m.database = first(env, "", "MARIADB_DATABASE", "MYSQL_DATABASE")
	m.rootPassword = first(env, "", "MARIADB_ROOT_PASSWORD", "MYSQL_ROOT_PASSWORD")
	m.user = first(env, "root", "MARIADB_USER", "MYSQL_USER")
	if m.password = first(env, "", "MARIADB_PASSWORD", "MYSQL_PASSWORD"); m.user == "root" {
		m.password = m.rootPassword
	}
	return m, m.wait(ctx)
}

// RedisFromCompose uses the server of a compose copy. The official images have
// no variable for a password, so REDIS_PASSWORD and --requirepass are read.
func RedisFromCompose(ctx context.Context, spec Spec, project *compose.Project) (*Redis, error) {
	container, addr, env, err := spec.inCopy(ctx, project, redisPort)
	if err != nil {
		return nil, err
	}
	r := &Redis{spec: spec, container: container, addr: addr, password: first(env, "", "REDIS_PASSWORD", "VALKEY_PASSWORD")}
	if r.password == "" {
		command, err := docker.Run(ctx, "container", "inspect", "--format", "{{range .Config.Cmd}}{{println .}}{{end}}", container)
		if err != nil {
			return nil, err
		}
		r.password = requirePass(command)
	}
	return r, r.wait(ctx)
}

// requirePass finds --requirepass in a command, one argument per line or the
// whole command line in one.
func requirePass(command string) string {
	words := strings.Fields(command)
	for i, w := range words {
		if w == "--requirepass" && i+1 < len(words) {
			return strings.Trim(words[i+1], `"'`)
		}
	}
	return ""
}

func connectionURL(scheme, user, password, addr, database string) string {
	return (&url.URL{Scheme: scheme, User: url.UserPassword(user, password), Host: addr, Path: "/" + database}).String()
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
