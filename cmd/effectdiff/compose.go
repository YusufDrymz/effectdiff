package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/YusufDrymz/effectdiff/internal/cleanup"
	"github.com/YusufDrymz/effectdiff/internal/compose"
	"github.com/YusufDrymz/effectdiff/internal/config"
	"github.com/YusufDrymz/effectdiff/internal/database"
)

// startCompose gives this version its own copy of the compose environment, from
// the files of its checkout.
func (v *version) startCompose(ctx context.Context, reg *cleanup.Registry, cfg *config.Config) error {
	if len(cfg.Compose.File) == 0 {
		return nil
	}
	v.copiedAt = time.Now()
	p, err := compose.Up(ctx, reg, compose.Spec{
		RunID: v.spec.RunID, Version: v.spec.Name, Files: cfg.Compose.File,
		Dir: v.spec.Dir, Without: cfg.Compose.Without, LogDir: v.spec.LogDir,
	})
	if err != nil {
		return err
	}
	v.copied = p
	for _, w := range p.Warnings {
		v.warnOnce("compose: " + w)
	}
	return nil
}

var composeWarnings struct {
	sync.Mutex
	seen map[string]bool
}

// warnOnce prints what holds for every copy of a run only once.
func (v *version) warnOnce(text string) {
	composeWarnings.Lock()
	defer composeWarnings.Unlock()
	key := v.spec.RunID + " " + text
	if composeWarnings.seen[key] {
		return
	}
	if composeWarnings.seen == nil {
		composeWarnings.seen = map[string]bool{}
	}
	composeWarnings.seen[key] = true
	_, _ = fmt.Fprintf(v.stderr, "warning: %s\n", text)
}

// statementsOnly hides that a server is PostgreSQL, so its rows are not watched.
type statementsOnly struct{ server }

func (v *version) composeServer(ctx context.Context, spec database.Spec) (server, error) {
	switch config.KindOf(spec.Key) {
	case config.Redis, config.Valkey:
		return database.RedisFromCompose(ctx, spec, v.copied)
	case config.MySQL, config.MariaDB:
		return database.MySQLFromCompose(ctx, spec, v.copied)
	}
	pg, err := database.PostgresFromCompose(ctx, spec, v.copied)
	if err != nil || v.onRows == nil {
		return pg, err
	}
	switch err := pg.LogRows(ctx); {
	case errors.Is(err, database.ErrStatementsOnly):
		v.warnOnce(err.Error() + ", the statements are compared instead")
		return statementsOnly{pg}, nil
	case err != nil:
		return nil, err
	}
	// The restart gave the server another port.
	if svc, ok := v.copied.Service(spec.Dependency.Compose); ok {
		svc.Ports[5432] = pg.Addr()
	}
	return pg, nil
}

// composeVars returns the values of {{ compose.<service>.<port> }} for setup
// commands, which run here, and for the service, which may run in a container.
func (v *version) composeVars(ctx context.Context, cfg *config.Config) (direct, reachable map[string]string, err error) {
	direct, reachable = map[string]string{}, map[string]string{}
	if v.copied == nil {
		return direct, reachable, nil
	}
	for _, ref := range cfg.ComposeRefs() {
		address, err := composeAddress(v.copied, ref)
		if err != nil {
			return nil, nil, err
		}
		direct[ref.Name()], reachable[ref.Name()] = address, address
		if v.inContainer() {
			// The port is only open on the loopback interface.
			if reachable[ref.Name()], err = v.forward(ctx, address); err != nil {
				return nil, nil, err
			}
		}
	}
	return direct, reachable, nil
}

func composeAddress(p *compose.Project, ref config.ComposeRef) (string, error) {
	svc, ok := p.Service(ref.Service)
	if !ok {
		return "", fmt.Errorf("{{ %s }}: %s", ref.Name(), noService(p, ref.Service))
	}
	if address := svc.Ports[ref.Port]; address != "" {
		return address, nil
	}
	has := "none, add the port to \"expose\""
	if len(svc.Ports) > 0 {
		var ports []string
		for _, port := range slices.Sorted(maps.Keys(svc.Ports)) {
			ports = append(ports, strconv.Itoa(port))
		}
		has = strings.Join(ports, ", ")
	}
	return "", fmt.Errorf("{{ %s }}: service %s has no TCP port %d, it has %s", ref.Name(), ref.Service, ref.Port, has)
}

func noService(p *compose.Project, name string) string {
	var names []string
	for _, s := range p.Services() {
		names = append(names, s.Name)
	}
	return fmt.Sprintf("there is no service %q in the compose file, it has %s", name, strings.Join(names, ", "))
}

// forward passes connections on to target from an address the container of the
// service can reach.
func (v *version) forward(ctx context.Context, target string) (string, error) {
	l, address, err := v.listen(ctx)
	if err != nil {
		return "", err
	}
	v.closers = append(v.closers, func() { _ = l.Close() })
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			go pipe(in, target)
		}
	}()
	return address, nil
}

// pipe copies in both directions until one side is done. The services at both
// ends are stopped with the run, which ends it as well.
func pipe(in net.Conn, target string) {
	defer func() { _ = in.Close() }()
	out, err := net.Dial("tcp", target)
	if err != nil {
		return
	}
	defer func() { _ = out.Close() }()
	done := make(chan struct{}, 2)
	for _, c := range [][2]net.Conn{{in, out}, {out, in}} {
		go func() {
			_, _ = io.Copy(c[0], c[1])
			done <- struct{}{}
		}()
	}
	<-done
}

// compose checks what can be known about the compose files without starting
// anything. It reports whether the later checks are worth running.
func (c *checkup) compose(ctx context.Context, dir string, cfg *config.Config) bool {
	if len(cfg.Compose.File) == 0 {
		return true
	}
	p, err := compose.Read(ctx, cfg.Compose.File, dir)
	if err != nil {
		c.fail(err, "compose")
		return false
	}
	before := c.problems
	for _, key := range slices.Sorted(maps.Keys(cfg.Dependencies)) {
		if name := cfg.Dependencies[key].Compose; name != "" {
			if _, ok := p.Service(name); !ok {
				c.fail(errors.New(noService(p, name)), "compose: %s", key)
			}
		}
	}
	// Ports of the images are only known once they are pulled.
	for _, ref := range cfg.ComposeRefs() {
		if _, ok := p.Service(ref.Service); !ok {
			c.fail(errors.New(noService(p, ref.Service)), "compose: {{ %s }}", ref.Name())
		} else if slices.Contains(cfg.Compose.Without, ref.Service) {
			c.fail(errors.New(`"compose.without" leaves it out`), "compose: {{ %s }}", ref.Name())
		}
	}
	for _, name := range cfg.Compose.Without {
		if _, ok := p.Service(name); !ok {
			c.warn("", "compose: %s, so \"without\" cannot leave it out", noService(p, name))
		}
	}
	for _, s := range p.Services() {
		if cfg.Service.Port != 0 && !slices.Contains(cfg.Compose.Without, s.Name) && listensOn(s, cfg.Service.Port) {
			c.warn(`If it is the service you are testing, add it to "compose.without", or each copy runs the old one next to it.`,
				"compose: service %s uses port %d, the same as service.port", s.Name, cfg.Service.Port)
		}
	}
	if c.problems > before {
		return false
	}
	c.ok("compose: %d services", len(p.Services()))
	return true
}

// listensOn looks at the port in the container and at the published one.
func listensOn(s compose.Service, port int) bool {
	for target, address := range s.Ports {
		if _, published, err := net.SplitHostPort(address); target == port || err == nil && published == strconv.Itoa(port) {
			return true
		}
	}
	return false
}
