package database

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/docker"
	"github.com/YusufDrymz/effectdiff/internal/runtime"
)

const (
	mysqlUser = "app"
	mysqlPort = 3306
	// The client is called mariadb in newer images of MariaDB.
	mysqlClient = `$(command -v mariadb || command -v mysql)`
)

// MySQL is a running MySQL or MariaDB server with a database for the service.
type MySQL struct {
	spec      Spec
	container string
	addr      string

	user, password, database string
	rootPassword             string
}

// StartMySQL starts an empty server and waits until it accepts connections.
func StartMySQL(ctx context.Context, reg *cleanup.Registry, spec Spec) (*MySQL, error) {
	m := &MySQL{spec: spec, container: spec.containerName(), user: mysqlUser, password: password, database: dbName, rootPassword: password}
	image := spec.Dependency.ImageOf(spec.Key)
	if err := docker.Pull(ctx, image, nil); err != nil {
		return nil, err
	}
	err := docker.Start(ctx, reg, docker.Container{
		RunID: spec.RunID, Name: m.container, Image: image, Port: mysqlPort,
		Env: []string{"MYSQL_ROOT_PASSWORD=" + password, "MYSQL_DATABASE=" + dbName, "MYSQL_USER=" + mysqlUser, "MYSQL_PASSWORD=" + password},
		// Losing data in a crash is fine here, waiting for the disk is not.
		Args: []string{"--innodb-flush-log-at-trx-commit=0", "--innodb-doublewrite=0", "--sync-binlog=0", "--performance-schema=OFF", "--max-connections=200"},
	})
	if err != nil {
		return nil, err
	}
	if m.addr, err = docker.Address(ctx, m.container, mysqlPort); err != nil {
		return nil, m.failed(ctx, "did not start")
	}
	if err := m.wait(ctx); err != nil {
		return nil, err
	}
	// Migrations create triggers, functions and sometimes other databases.
	return m, m.sql(ctx, "GRANT ALL PRIVILEGES ON *.* TO '"+mysqlUser+"'@'%' WITH GRANT OPTION; SET GLOBAL log_bin_trust_function_creators = 1")
}

func (m *MySQL) wait(ctx context.Context) error {
	deadline := time.Now().Add(2 * startTimeout) // MySQL sets itself up on the first start
	for {
		// Over TCP, because during initialization the server only has a socket.
		_, err := m.client(ctx, m.user, "--protocol=tcp -h 127.0.0.1 -e 'SELECT 1'", nil)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		running, _ := docker.Run(ctx, "container", "inspect", "--format", "{{.State.Running}}", m.container)
		if strings.TrimSpace(running) != "true" {
			return m.failed(ctx, "did not start")
		}
		if time.Now().After(deadline) {
			return m.failed(ctx, fmt.Sprintf("was not ready after %s", 2*startTimeout))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (m *MySQL) failed(ctx context.Context, what string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	out, _ := docker.Run(ctx, "logs", "--tail", "20", m.container)
	return &runtime.LogError{Msg: m.spec.Key + " " + what, Log: strings.TrimSpace(out)}
}

// Key is the name of the dependency in the config.
func (m *MySQL) Key() string { return m.spec.Key }

// Addr is where the server listens, without the proxy.
func (m *MySQL) Addr() string { return m.addr }

// Vars returns the values for {{ mysql.<name>.* }} with the server at addr.
func (m *MySQL) Vars(addr string) map[string]string {
	host, port, _ := net.SplitHostPort(addr)
	k := m.spec.Key + "."
	return map[string]string{
		k + "url": connectionURL("mysql", m.user, m.password, addr, m.database),
		// The form of the Go driver.
		k + "dsn":  fmt.Sprintf("%s:%s@tcp(%s)/%s?parseTime=true", m.user, m.password, addr, m.database),
		k + "host": host, k + "port": port, k + "user": m.user, k + "password": m.password, k + "database": m.database,
	}
}

// Setup runs the setup steps. env is what the service will get, with the direct
// address of the server.
func (m *MySQL) Setup(ctx context.Context, reg *cleanup.Registry, env []string, vars map[string]string) error {
	host, port, _ := net.SplitHostPort(m.addr)
	env = append(env, "MYSQL_HOST="+host, "MYSQL_TCP_PORT="+port, "MYSQL_PWD="+m.password)
	if err := m.spec.setup(ctx, reg, env, vars, m.runFile); err != nil {
		return err
	}
	// The proxy cannot take part in a full login with caching_sha2_password. After
	// one login over the socket the server only asks for the short form.
	_, err := m.client(ctx, m.user, "--protocol=socket -e 'SELECT 1'", nil)
	return m.clientError(ctx, m.spec.Key, err)
}

func (m *MySQL) runFile(ctx context.Context, title string, f *os.File) error {
	db := ""
	if m.database != "" {
		db = shellQuote(m.database)
	}
	_, err := m.client(ctx, m.user, db, f)
	return m.clientError(ctx, title, err)
}

func (m *MySQL) sql(ctx context.Context, statements string) error {
	_, err := m.client(ctx, "root", "", strings.NewReader(statements))
	return m.clientError(ctx, m.spec.Key, err)
}

// client runs the command line client of the image, so it does not have to be
// installed here.
func (m *MySQL) client(ctx context.Context, user, args string, stdin io.Reader) (string, error) {
	secret := m.password
	if user == "root" {
		secret = m.rootPassword
	}
	return docker.Cmd{
		Args:  []string{"exec", "-i", "-e", "MYSQL_PWD=" + secret, m.container, "sh", "-c", "exec " + mysqlClient + " --batch -u " + shellQuote(user) + " " + args},
		Stdin: stdin,
	}.Run(ctx)
}

func (m *MySQL) clientError(ctx context.Context, title string, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%s: %w", title, err)
}

// Tables returns the number of tables in the database of the service.
func (m *MySQL) Tables(ctx context.Context) (int, error) {
	out, err := m.client(ctx, m.user, "--skip-column-names -e \"SELECT count(*) FROM information_schema.tables WHERE table_schema = DATABASE()\" "+shellQuote(m.database), nil)
	if err != nil {
		return 0, m.clientError(ctx, m.spec.Key, err)
	}
	return strconv.Atoi(strings.TrimSpace(out))
}
