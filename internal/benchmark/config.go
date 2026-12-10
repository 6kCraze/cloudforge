// Package benchmark implements opt-in developer tooling, not processing-engine behavior.
package benchmark

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const EngineCommit = "c28942c02eae650466799ed840db98ebae552af3"
const Profile = "v060-thumbnail"
const Namespace = "cloudforge_benchmark"

type Options struct {
	Profile, EnvFile, Repo  string
	Images, Workers, Repeat int
	Timeout                 time.Duration
	Run, Smoke              bool
}

func Parse(args []string) (Options, error) {
	o := Options{}
	f := flag.NewFlagSet("benchmark", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&o.Profile, "profile", Profile, "pinned v0.6.0 thumbnail profile")
	f.StringVar(&o.EnvFile, "env-file", ".env.benchmark", "dedicated benchmark configuration")
	f.StringVar(&o.Repo, "repo", ".", "CloudForge checkout")
	f.IntVar(&o.Images, "images", 10, "10 or 25; 2 only with --smoke")
	f.IntVar(&o.Workers, "workers", 1, "one or two workers")
	f.IntVar(&o.Repeat, "repeat", 1, "one to three sequential experiments")
	f.DurationVar(&o.Timeout, "timeout", 2*time.Minute, "per-experiment workload deadline")
	f.BoolVar(&o.Run, "run", false, "explicitly execute workload; default is offline preflight")
	f.BoolVar(&o.Smoke, "smoke", false, "two-image functional smoke, not a scaling result")
	if err := f.Parse(args); err != nil {
		return o, errors.New("invalid benchmark arguments; see docs/benchmarks.md")
	}
	if len(f.Args()) != 0 || o.Profile != Profile || o.Workers < 1 || o.Workers > 2 || o.Repeat < 1 || o.Repeat > 3 || o.Timeout < 10*time.Second || o.Timeout > 5*time.Minute {
		return o, errors.New("unsupported profile, worker count, repetitions, timeout, or positional arguments")
	}
	if (o.Smoke && (o.Images != 2 || o.Workers != 1 || o.Repeat != 1)) || (!o.Smoke && o.Images != 10 && o.Images != 25) {
		return o, errors.New("use 10/25 images, or --smoke --images 2 --workers 1 --repeat 1")
	}
	return o, nil
}

type Targets struct{ Database, Broker, Management string }

// LoadTargets never reads .env, TEST_* variables, or inherited runtime credentials.
func LoadTargets(path string) (Targets, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Targets{}, errors.New("benchmark configuration is missing or unreadable; no development fallback")
	}
	values := map[string]string{}
	allowed := map[string]bool{"BENCH_DATABASE_URL": true, "BENCH_RABBITMQ_URL": true, "BENCH_MANAGEMENT_URL": true}
	for _, line := range strings.Split(strings.TrimPrefix(string(b), "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		_, duplicate := values[k]
		if !ok || !allowed[k] || duplicate {
			return Targets{}, errors.New("unknown or duplicate benchmark configuration key")
		}
		values[k] = strings.Trim(strings.TrimSpace(v), "\"'")
	}
	t := Targets{values["BENCH_DATABASE_URL"], values["BENCH_RABBITMQ_URL"], values["BENCH_MANAGEMENT_URL"]}
	return t, ValidateTargets(t)
}

func ValidateTargets(t Targets) error {
	for _, entry := range []struct {
		raw string
		db  bool
	}{{t.Database, true}, {t.Broker, false}} {
		u, err := url.Parse(entry.raw)
		if err != nil || u.User == nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") || u.Path != "/"+Namespace || u.RawPath != "" || u.Fragment != "" || u.User.Username() != Namespace {
			return errors.New("unsafe benchmark target: require local cloudforge_benchmark database/vhost and account")
		}
		pw, ok := u.User.Password()
		port, portErr := strconv.Atoi(u.Port())
		if portErr != nil || port < 1 || port > 65535 {
			return errors.New("benchmark connection URLs require explicit valid ports")
		}
		if !ok || len(pw) < 16 || strings.Contains(strings.ToUpper(pw), "REPLACE") || strings.Contains(pw, "\x00") {
			return errors.New("benchmark targets require dedicated non-placeholder passwords of at least 16 characters")
		}
		if entry.db {
			if (u.Scheme != "postgres" && u.Scheme != "postgresql") || (u.RawQuery != "" && u.RawQuery != "sslmode=disable") {
				return errors.New("unsafe PostgreSQL benchmark options")
			}
			cfg, err := pgx.ParseConfig(entry.raw)
			if err != nil || cfg.Database != Namespace || cfg.User != Namespace || cfg.Host != u.Hostname() || int(cfg.Port) != port || len(cfg.Fallbacks) > 0 || len(cfg.RuntimeParams) > 0 {
				return errors.New("unsafe resolved PostgreSQL benchmark target")
			}
		} else if u.Scheme != "amqp" || u.RawQuery != "" {
			return errors.New("unsafe AMQP benchmark options")
		}
	}
	m, err := url.Parse(t.Management)
	b, _ := url.Parse(t.Broker)
	if err != nil || m.Scheme != "http" || m.Hostname() != b.Hostname() || m.Port() == "" || m.User != nil || m.RawQuery != "" || m.Fragment != "" || (m.Path != "" && m.Path != "/") {
		return errors.New("management URL must be credential-free HTTP on the same local broker host with an explicit port")
	}
	port, e := strconv.Atoi(m.Port())
	if e != nil || port < 1 || port > 65535 {
		return errors.New("invalid management port")
	}
	return nil
}

func RequestSizes(n int) []int {
	var sizes []int
	for n > 0 {
		size := min(n, 4)
		sizes = append(sizes, size)
		n -= size
	}
	return sizes
}

func resolveOptions(o *Options) error {
	root, err := filepath.Abs(o.Repo)
	if err != nil {
		return err
	}
	o.Repo = root
	if !filepath.IsAbs(o.EnvFile) {
		o.EnvFile = filepath.Join(root, o.EnvFile)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return fmt.Errorf("repo must be the CloudForge checkout")
	}
	return nil
}
