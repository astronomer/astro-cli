//go:build !windows

// Package localstandalone runs local Airflow as host processes from the
// project's uv-managed venv: the standalone-mode implementation of the
// pkg/localrt Airflow contract. The lifecycle is lifted from
// Astro Desktop's standalone runtime — callback-based, context-aware,
// with state cleared on failed health so a reused PID cannot masquerade as
// a running Airflow — adapted onto the v2 plan/state/proxy seams, with the
// environment provisioned by pkg/uv from the project's pyproject.toml
// instead of desktop's Dockerfile/constraints pipeline.
//
// Like the docker engine it lives under pkg/localrt/internal/, reachable only
// from inside that module; consumers enter through localrt.Runtime.
//
// Per the layer rules, nothing here prints: progress flows through
// rt.Callbacks and errors return typed.
package localstandalone

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/astronomer/astro-cli/pkg/airflowrt"
	"github.com/astronomer/astro-cli/pkg/localrt/internal/localprune"
	"github.com/astronomer/astro-cli/pkg/localrt/internal/localshared"
	"github.com/astronomer/astro-cli/pkg/localrt/internal/localstate"
	"github.com/astronomer/astro-cli/pkg/localrt/rt"
	"github.com/astronomer/astro-cli/pkg/localrt/supervise"
	"github.com/astronomer/astro-cli/pkg/proxy"
	"github.com/astronomer/astro-cli/pkg/uv"
)

const (
	defaultAPIServerPort = 8080
	// defaultHealthTimeout bounds the wait for `airflow standalone` to come
	// up. First runs initialize the metadata database, so this is generous.
	defaultHealthTimeout = 5 * time.Minute
	// exitPollInterval is how often the health wait checks that what it is
	// waiting for still exists. Short, because the whole point is to answer as
	// soon as the child goes rather than at the end of the timeout above, and
	// cheap: it is a signal 0 to a process group.
	exitPollInterval = 250 * time.Millisecond
	// stateDirPerm is owner-only, matching the record store.
	stateDirPerm = 0o700
	logFileName  = "airflow.log"
)

// ErrNotStandaloneMode reports a record this engine does not own.
var ErrNotStandaloneMode = errors.New("this project's local Airflow is not running in standalone mode")

// venvSyncer is the slice of pkg/uv the engine needs; tests fake it so no
// real uv or Python ever runs.
type venvSyncer interface {
	EnsureSynced(ctx context.Context, project, python string, stdio uv.Stdio) error
	// PipInstall adds to an environment that already exists, which is what a
	// hot install is: EnsureSynced would resolve the whole set and can remove
	// what the manifest no longer names, out from under a running scheduler.
	PipInstall(ctx context.Context, project, pythonBin string, reqs []string, constraint string, stdio uv.Stdio) error
}

// launchFunc starts the supervisor process detached: its own process
// group, no tie to the caller's lifetime. It returns the child's PID,
// which Setpgid makes the process group ID too.
type launchFunc func(dir string, env []string, name string, args ...string) (int, error)

// Engine implements standalone mode. The function fields are seams:
// production values come from New, tests replace them so no real uv,
// Airflow, or signal ever runs in unit tests (the localdocker Commander
// pattern).
type Engine struct {
	routes *proxy.Store
	// daemon is the reverse-proxy lifecycle: started after a route lands so
	// <name>.localhost resolves, reaped when the last route goes. Nil on
	// Windows and in tests, where localshared.EnsureDaemon/ReapDaemon no-op.
	daemon rt.ProxyDaemon

	cmd       Commander
	uv        func(ctx context.Context, emit func(rt.LogLine)) (venvSyncer, error)
	launch    launchFunc
	prepAF2   func(projectPath string) error
	health    func(ctx context.Context, port string, timeout time.Duration, cfg airflowrt.HealthCheckConfig) error
	portFree  func(port string) bool
	allocPort func() (string, error)
	kill      func(pid int, sig syscall.Signal) error
	selfExe   func() (string, error)
	goos      string
	goarch    string
	now       func() time.Time

	healthTimeout time.Duration
	stopTimeout   time.Duration
	stopPoll      time.Duration
}

// SetHealthTimeout bounds how long a start waits for Airflow to answer.
//
// A setter rather than another parameter on New, which already takes three and
// would take a fourth that almost every caller leaves at its default. See
// localrt.Config.HealthTimeout for why this is configurable at all.
func (e *Engine) SetHealthTimeout(d time.Duration) {
	// Guarded here rather than only at the caller: a zero would make every
	// context expire on creation, so every start would fail instantly having
	// brought the runtime all the way up. The rule that non-positive means
	// "keep the default" belongs with the field it protects.
	if d > 0 {
		e.healthTimeout = d
	}
}

// New builds the production engine. routesDir is where pkg/proxy keeps
// routes.json (~/.astro/proxy); the composition root supplies it because
// this package must not read config.
func New(routesDir string, daemon rt.ProxyDaemon, uvOpts UVOptions) *Engine {
	s := proxy.NewStore(routesDir, proxy.WithRouteLiveness(localprune.RouteAlive))
	return &Engine{
		routes:        s,
		daemon:        daemon,
		cmd:           execCommander{},
		uv:            uvClientFactory(uvOpts),
		launch:        launchDetached,
		prepAF2:       prepDarwinAF2,
		health:        checkHealth,
		portFree:      proxy.IsPortAvailable,
		allocPort:     s.AllocatePort,
		kill:          syscall.Kill,
		selfExe:       os.Executable,
		goos:          goruntime.GOOS,
		goarch:        goruntime.GOARCH,
		now:           time.Now,
		healthTimeout: defaultHealthTimeout,
		stopTimeout:   airflowrt.StopTimeout,
		stopPoll:      airflowrt.StopPollInterval,
	}
}

// uvClientFactory discovers uv lazily — at Start, not engine construction — so
// every other operation (status, stop, logs) works on a machine whose uv
// disappeared. The cache dir is shared across projects under the astro
// cache root, so Python toolchains and wheels download once — unless the
// embedder names its own, which is how it keeps one cache rather than two.
func uvClientFactory(opts UVOptions) func(context.Context, func(rt.LogLine)) (venvSyncer, error) {
	return func(ctx context.Context, emit func(rt.LogLine)) (venvSyncer, error) {
		cache, err := uvCacheDir(opts)
		if err != nil {
			return nil, err
		}
		return uv.New(ctx, uv.Options{
			BinDir:         opts.BinDir,
			CacheDir:       cache,
			NoConfig:       opts.NoConfig,
			HermeticEnv:    opts.HermeticEnv,
			OnCertFallback: opts.OnCertFallback,
			// Reported through the start's own progress channel rather than a
			// hook on the runtime, because that is what it is: one event in one
			// start. A construction-time callback would carry no project — the
			// consumer builds one Runtime and starts every project through it —
			// and would interleave unpredictably with the uv output it belongs
			// beside, which travels this way already.
			OnSyncRetry: func(cause error) {
				emit(rt.LogLine{
					Component: "uv",
					Text:      "the environment could not be synced, so it was rebuilt from scratch and is being installed again: " + cause.Error(),
				})
			},
		})
	}
}

// checkHealth adapts pkg/airflowrt's poller to the engine's seam shape.
func checkHealth(ctx context.Context, port string, timeout time.Duration, cfg airflowrt.HealthCheckConfig) error {
	return airflowrt.CheckHealth(ctx, port, timeout, cfg)
}

// Start provisions the project venv with uv, launches `airflow standalone`
// detached, and waits for it to become healthy. The state record is written
// as soon as the process starts, so stop and status work during the health
// wait; the proxy route is registered only after health passes. On failed
// health the process group is killed and the record cleared — leaving them
// would make the next Start mistake a reused PID for a running Airflow
// (desktop's PID-reuse-after-failed-health bug).
func (e *Engine) Start(ctx context.Context, p rt.Plan, cb rt.Callbacks) (af rt.Airflow, err error) {
	if p.Mode != rt.ModeStandalone {
		return nil, fmt.Errorf("localstandalone got a %q plan", p.Mode)
	}
	projectPath, err := filepath.Abs(p.ProjectPath)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", p.ProjectPath, err)
	}
	if err := e.checkNotRunning(projectPath); err != nil {
		return nil, err
	}
	rt.OnState(cb, rt.StateStarting, nil)
	// Every failure from here on reports StateError, once, with whatever error
	// is actually returned — the same deferred emit localdocker.Start uses,
	// for the reason its comment gives: emitting per site covers the exits
	// somebody noticed and leaves the rest ending the stream on "starting",
	// where a consumer has to read silence as failure. This engine had one
	// such emit, on the failed-health path, and a dozen exits without one,
	// including both ways an interrupt leaves.
	defer func() {
		if err != nil {
			rt.OnState(cb, rt.StateError, err)
		}
	}()

	hostname, err := localshared.PlanHostname(p, projectPath)
	if err != nil {
		return nil, err
	}
	stateDir, err := planStateDir(p, projectPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(stateDir, stateDirPerm); err != nil {
		return nil, fmt.Errorf("creating %s: %w", stateDir, err)
	}
	if err := e.syncVenv(ctx, projectPath, p.PythonVersion, cb); err != nil {
		return nil, err
	}

	airflowHome := planAirflowHome(p, projectPath)
	if err := prepareHome(projectPath, airflowHome, p.AirflowHome == "", cb, e.now); err != nil {
		return nil, err
	}

	major := airflowMajor(p.AirflowVersion)
	bin, args, needsAF2Prep := launchCommand(e.goos, major, projectPath)
	if needsAF2Prep {
		if err := e.prepAF2(projectPath); err != nil {
			return nil, err
		}
	} else if err := clearDarwinAF2(projectPath); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(projectPath, ".venv", "bin", "airflow")); err != nil {
		return nil, errors.New("the project environment has no airflow command; add an Airflow distribution (e.g. apache-airflow) to pyproject.toml and retry")
	}
	// One value, used twice: the supervisor captures into it, and a failed
	// start names it. Recomputing the second from rt.StateDir would ignore a
	// plan that relocated the state directory and name a file that is not the
	// one being written.
	logPath := filepath.Join(stateDir, logFileName)
	bin, args, err = e.superviseArgs(bin, args, logPath, p.StopWithSession)
	if err != nil {
		return nil, err
	}

	// Asked between the sync finishing and the launch, because that gap is
	// real: uv can complete successfully in the same moment the signal
	// arrives, and a successful command reports no error whatever the context
	// says. Without this an interrupt during the sync went on to start an
	// Airflow nobody asked for, and the branch below then left it running —
	// the opposite of what an interrupt during provisioning promises.
	if ctx.Err() != nil {
		return nil, &startInterrupted{err: ctx.Err(), left: "Airflow was not started"}
	}

	// The port is chosen here, just before the launch, and not before the
	// sync: the sync can take minutes on a cold cache, and a port that was
	// free when it began could be taken by then, by another project starting
	// beside this one, which picked the same default. This Airflow would
	// fail to bind it while the health check below was answered by the
	// other, and this project's URL would be routed to the wrong Airflow.
	// ChoosePort never fails over a busy port (it allocates another), so
	// choosing first bought no early error.
	port, err := localshared.ChoosePort(p.RequestedPort, defaultAPIServerPort, e.portFree, e.allocPort)
	if err != nil {
		return nil, err
	}

	env := e.buildEnv(p, projectPath, stateDir, airflowHome, port)
	pid, err := e.launch(projectPath, env, bin, args...)
	if err != nil {
		return nil, fmt.Errorf("starting airflow: %w", err)
	}

	rec := localstate.Record{
		ProjectPath: projectPath,
		Mode:        rt.ModeStandalone,
		PID:         pid,
		// launch sets Setpgid, so the child leads its own group and the
		// pgid equals its PID.
		Pgid:     pid,
		Port:     port,
		Hostname: hostname,
		// The generation this process was launched for, so whatever talks to it
		// later follows the process rather than a manifest that may since have
		// been edited.
		AirflowMajor:    major,
		StartedAt:       e.now().UTC(),
		StopWithSession: p.StopWithSession,
	}
	if err := localstate.Save(rec); err != nil {
		// Nothing on disk names this group now, so it has to go all the way
		// down here rather than be asked nicely and forgotten.
		e.endGroup(ctx, rec)
		return nil, err
	}
	// The route lands BEFORE the health wait, which is what docker mode does
	// and for the same reason: the wait can be interrupted, and a project left
	// running from an interrupted start has to be as reachable as one left
	// running from a completed one.
	//
	// Registering it afterwards looked equivalent and was not. Ctrl-C a few
	// seconds into a start — easy on a warm uv cache — and the cancellation
	// branch below returned with Airflow running and recorded but never
	// routed, so `astro local status` printed a <name>.localhost URL that 404s
	// for as long as the project stays up, and `astro local start` refused to
	// fix it because it could see a live runtime. The branch's own comment
	// claimed it left things "the same shape as docker mode"; docker had the
	// route by this point and standalone did not.
	e.recordRegisteredHostname(&rec, e.addRoute(rec, cb), cb)

	cfg := airflowrt.HealthCheckConfig{}
	if major == "2" {
		cfg.AirflowMajorVersion = "2"
	}
	if healthErr := e.waitHealthy(ctx, rec, strconv.Itoa(port), cfg, logPath); healthErr != nil {
		return nil, e.afterFailedHealth(ctx, p, rec, healthErr)
	}

	localshared.EnsureDaemon(e.daemon, cb, e.now(), rec.Hostname)
	rt.OnState(cb, rt.StateRunning, nil)
	return &airflow{eng: e, rec: rec}, nil
}

// afterFailedHealth decides what a start that never became healthy leaves
// behind, and returns the error that says so.
//
// Canceled with the runtime up and nothing about to reap it: leave Airflow
// starting in the background, recorded AND routed, the same shape as docker
// mode — `astro local stop` reaps all of it. The daemon is not started here,
// so the named URL begins answering when the next command brings it up; the
// route it needs is already there.
//
// Both of the other conditions are load-bearing, and claiming the runtime
// survives without checking them was wrong twice over:
//
//   - StopWithSession armed the supervisor's parent watch, so Airflow is
//     killed the moment this process exits. Telling the reader it is still
//     starting is false by the time they read it, and the record left behind
//     turns up as "stopped (stale)".
//   - A start can be canceled in the same moment Airflow dies of its own
//     accord. waitHealthy knows — it returns "Airflow exited while starting"
//     with the log path — and preferring the cancellation threw that away to
//     announce a runtime that is not there.
//
// Either way the teardown is what should run, and the error it reports is the
// one that says what happened.
func (e *Engine) afterFailedHealth(ctx context.Context, p rt.Plan, rec localstate.Record, healthErr error) error {
	if ctx.Err() != nil && !p.StopWithSession && e.groupAlive(rec) {
		return &startInterrupted{err: ctx.Err(), left: leftRunning(rec.Port)}
	}
	e.endGroup(ctx, rec)
	// The route goes with the record now that it is added before the wait.
	// Leaving it would point the proxy at a port this engine has just killed,
	// and the next project to take that port would answer for this hostname.
	err := healthErr
	if rmErr := errors.Join(localshared.RemoveRoute(e.routes, rec.Hostname, rec.ProjectPath, e.daemon), localstate.Remove(rec.ProjectPath)); rmErr != nil {
		err = errors.Join(err, rmErr)
	}
	// An interrupt that lands on a session-tied start is still an interrupt,
	// and saying so beats reporting the health wait's own cancellation. When
	// Airflow died instead, err already says that and names the log, which is
	// better than anything this could add.
	if ctx.Err() != nil && p.StopWithSession {
		return &startInterrupted{err: ctx.Err(), left: "Airflow was stopped with this session"}
	}
	return err
}

// startInterrupted reports a start cut short by a canceled context, and says
// what the interrupt left behind.
//
// What it left is the whole point. "context canceled" names a Go value and
// describes the mechanism; a start can be interrupted before Airflow exists,
// after it is up and staying up, or after it is up and about to be reaped with
// the session, and those are three different things for the person deciding
// what to do next. So the outcome is a field rather than something the reader
// is left to infer.
//
// Unwraps to the context's error, so errors.Is(err, context.Canceled) still
// holds for anything deciding whether this was a cancellation.
type startInterrupted struct {
	err error
	// left says what is true now, in the words the reader needs.
	left string
}

func (e *startInterrupted) Error() string { return "interrupted: " + e.left }

func (e *startInterrupted) Unwrap() error { return e.err }

// leftRunning is what an interrupt leaves when Airflow is up and nothing is
// going to reap it.
//
// The port rather than the hostname, because the hostname is the one that
// might not answer yet: the proxy daemon is not started on this path, so the
// named URL begins working when the next command brings it up, while the port
// answers as soon as Airflow finishes its own startup.
func leftRunning(port int) string {
	return fmt.Sprintf(
		"Airflow is still starting on port %d; astro local status shows it, astro local stop ends it",
		port)
}

// checkNotRunning refuses to start over a live record. A dead record is
// stale state from an unclean shutdown and gets overwritten.
func (e *Engine) checkNotRunning(projectPath string) error {
	rec, err := localstate.Load(projectPath)
	if errors.Is(err, localstate.ErrNotRunning) {
		return nil
	}
	if err != nil {
		return err
	}
	if rec.Mode != rt.ModeStandalone {
		return fmt.Errorf("this project's local Airflow is already recorded in %s mode; stop it first with astro local stop", rec.Mode)
	}
	if e.groupAlive(rec) {
		return fmt.Errorf("local Airflow is already running for this project (PID %d); astro local stop stops it", rec.PID)
	}
	return nil
}

// Sync provisions the project environment and stops there — Start's first
// step, on its own.
//
// Deliberately does NOT require a record or refuse a running project. A
// project nobody has started is the case this exists for, and a caller that
// wants packages added to a LIVE Airflow wants HotInstall, which leaves the
// scheduler up. Running this against a running project rebuilds the venv
// underneath it, which is the caller's decision to make and not one this can
// tell apart from the ordinary case.
func (e *Engine) Sync(ctx context.Context, p rt.Plan, cb rt.Callbacks) (err error) {
	if p.Mode != "" && p.Mode != rt.ModeStandalone {
		return fmt.Errorf("localstandalone got a %q plan", p.Mode)
	}
	projectPath, err := filepath.Abs(p.ProjectPath)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", p.ProjectPath, err)
	}
	// Reported the way Start reports, for the reason Start's own comment
	// gives: a consumer wiring one set of Callbacks cannot be left reading
	// silence as either outcome. This is a shorter sequence than a start, but
	// it is the same minutes of resolve and download behind it.
	rt.OnState(cb, rt.StateStarting, nil)
	defer func() {
		if err != nil {
			rt.OnState(cb, rt.StateError, err)
		}
	}()
	return e.syncVenv(ctx, projectPath, p.PythonVersion, cb)
}

// syncVenv provisions <project>/.venv via uv. EnsureSynced carries the
// completion marker and wipe-and-retry that recover poisoned venvs (uv
// tracks installs inside the venv, so an interrupted run fails later
// installs with metadata errors — desktop's uv-metadata-poisoning bug,
// handled in pkg/uv).
func (e *Engine) syncVenv(ctx context.Context, projectPath, python string, cb rt.Callbacks) error {
	// One emitter for everything this step reports, so uv's own output and the
	// notices about it arrive on the same channel, in order, stamped by the
	// same clock. A line that already carries a time keeps it.
	emit := func(l rt.LogLine) {
		if l.Time.IsZero() {
			l.Time = e.now()
		}
		if cb.OnLine != nil {
			cb.OnLine(l)
		}
	}
	if err := checkPlatform(projectPath, e.goos, e.goarch); err != nil {
		return err
	}
	client, err := e.uv(ctx, emit)
	if err != nil {
		return err
	}
	w := &rt.LineWriter{Emit: func(line string) {
		emit(rt.LogLine{Component: "uv", Text: line})
	}}
	err = client.EnsureSynced(ctx, projectPath, python, uv.Stdio{Out: w, Err: w})
	w.Flush()
	if err != nil {
		return fmt.Errorf("preparing the project environment: %w", err)
	}
	return nil
}

// launchCommand picks the binary and arguments that run Airflow. AF2 on
// macOS launches through a Python shim instead of `airflow standalone`:
// gunicorn forks workers that inherit corrupted ObjC runtime state and
// SIGSEGV (desktop's AF2 macOS fork-safety bug); the shim plus the patches
// prepDarwinAF2 writes avoid the fork paths entirely.
func launchCommand(goos, airflowMajor, projectPath string) (bin string, args []string, needsAF2Prep bool) {
	venvBin := filepath.Join(projectPath, ".venv", "bin")
	if airflowMajor == "2" && goos == goosDarwin {
		return filepath.Join(venvBin, "python"), []string{filepath.Join(venvBin, af2ShimName)}, true
	}
	return filepath.Join(venvBin, "airflow"), []string{"standalone"}, false
}

const af2ShimName = "_standalone_macos.py"

// pickleFixName is the AF2 LocalExecutor plugin prepDarwinAF2 writes into
// the project's plugins directory.
const pickleFixName = "fix_local_executor_pickle.py"

// prepDarwinAF2 writes the three macOS AF2 fork-safety pieces into place:
// the standalone shim, the site-packages fork/setproctitle patch, and the
// LocalExecutor pickle-fix plugin.
func prepDarwinAF2(projectPath string) error {
	venvBin := filepath.Join(projectPath, ".venv", "bin")
	if err := os.WriteFile(filepath.Join(venvBin, af2ShimName), airflowrt.AF2DarwinShim, airflowrt.FilePermissions); err != nil {
		return fmt.Errorf("writing the macOS standalone shim: %w", err)
	}
	if err := airflowrt.WriteDarwinForkSafetyPatch(filepath.Join(projectPath, ".venv")); err != nil {
		return fmt.Errorf("writing the macOS fork-safety patch: %w", err)
	}
	pluginsDir := filepath.Join(projectPath, "plugins")
	if err := os.MkdirAll(pluginsDir, airflowrt.DirPermissions); err != nil {
		return fmt.Errorf("creating %s: %w", pluginsDir, err)
	}
	pickleFix := filepath.Join(pluginsDir, pickleFixName)
	if _, err := os.Stat(pickleFix); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(pickleFix, airflowrt.AF2PickleFixPlugin, airflowrt.FilePermissions); err != nil {
			return fmt.Errorf("writing the LocalExecutor pickle fix plugin: %w", err)
		}
	}
	return nil
}

// clearDarwinAF2 removes what prepDarwinAF2 wrote, for a project that no
// longer launches through the shim: one upgraded from AF2 to AF3 on macOS
// keeps its .venv, and the fork-safety patch in it deletes the os.fork that
// AF3's Dag processor needs. It runs on every such start, not only after an
// upgrade, because nothing records that a project used to be AF2. The plugin
// goes only while it is still byte-for-byte ours: prepDarwinAF2 never
// overwrites a file at that path, so anything else there is the user's.
func clearDarwinAF2(projectPath string) error {
	venv := filepath.Join(projectPath, ".venv")
	if err := airflowrt.RemoveDarwinForkSafetyPatch(venv); err != nil {
		return fmt.Errorf("removing the macOS AF2 fork-safety patch: %w", err)
	}
	if err := os.Remove(filepath.Join(venv, "bin", af2ShimName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing the macOS AF2 standalone shim: %w", err)
	}
	pickleFix := filepath.Join(projectPath, "plugins", pickleFixName)
	data, err := os.ReadFile(pickleFix)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", pickleFix, err)
	}
	if bytes.Equal(data, airflowrt.AF2PickleFixPlugin) {
		if err := os.Remove(pickleFix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing the LocalExecutor pickle fix plugin: %w", err)
		}
	}
	return nil
}

// superviseArgs wraps the launch in `astro __supervise`. Every launch goes
// through the supervisor because it owns the capped log file — a pipe from
// this process would close when the CLI exits, and detached Airflow must
// keep logging after that. stopWithSession additionally arms the parent
// watch, which kills Airflow when this process exits — how StopWithSession
// holds even when the starter dies without running its stop path.
func (e *Engine) superviseArgs(bin string, args []string, logPath string, stopWithSession bool) (wrappedBin string, wrappedArgs []string, err error) {
	exe, err := e.selfExe()
	if err != nil {
		return "", nil, fmt.Errorf("resolving the astro binary for supervision: %w", err)
	}
	wrapped := []string{supervise.Subcommand, supervise.LogFileFlag, logPath}
	if stopWithSession {
		wrapped = append(wrapped, supervise.ParentPIDFlag, strconv.Itoa(os.Getpid()))
	}
	wrapped = append(wrapped, "--", bin)
	wrapped = append(wrapped, args...)
	return exe, wrapped, nil
}

// Attach returns a handle to a standalone Airflow from its state record
// alone.
func (e *Engine) Attach(projectPath string) (rt.Airflow, error) {
	rec, err := localstate.Load(projectPath)
	if err != nil {
		return nil, err
	}
	if rec.Mode != rt.ModeStandalone {
		return nil, ErrNotStandaloneMode
	}
	return &airflow{eng: e, rec: rec}, nil
}

// Stopped returns a handle for running commands in a project whose Airflow is
// not running: the venv the last start or sync built, under the environment a
// start of p would give Airflow. Built from the plan rather than a record, it
// carries the plan's Env and SecretEnv layers, which a handle from Attach
// cannot. It provisions nothing, so a project with no venv is refused with a
// pointer at a start, which builds one.
func (e *Engine) Stopped(p rt.Plan) (rt.Airflow, error) {
	projectPath, err := filepath.Abs(p.ProjectPath)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", p.ProjectPath, err)
	}
	if _, err := os.Stat(filepath.Join(projectPath, ".venv", "bin", "python")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w, and it has no environment yet: astro local start builds one, or astro local start --docker runs it in Docker", localstate.ErrNotRunning)
		}
		return nil, err
	}
	stateDir, err := planStateDir(p, projectPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(stateDir, stateDirPerm); err != nil {
		return nil, fmt.Errorf("creating %s: %w", stateDir, err)
	}
	port := p.RequestedPort
	if port <= 0 {
		port = defaultAPIServerPort
	}
	env := e.buildEnv(p, projectPath, stateDir, planAirflowHome(p, projectPath), port)
	return &airflow{
		eng: e,
		rec: localstate.Record{ProjectPath: projectPath, Mode: rt.ModeStandalone},
		env: append(env, "VIRTUAL_ENV="+filepath.Join(projectPath, ".venv")),
	}, nil
}

// LogHandle returns a handle for reading a stopped project's persisted log
// file, without a live record: the standalone log file outlives the record
// (Stop removes the record but not the log), and its path derives from the
// project's state dir. Logs on this handle reads the backlog and, since a
// zero pgid reads as not alive, a follow ends once the file is drained.
func (e *Engine) LogHandle(projectPath string) (rt.Airflow, error) {
	abs, err := filepath.Abs(projectPath)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", projectPath, err)
	}
	return &airflow{eng: e, rec: localstate.Record{ProjectPath: abs, Mode: rt.ModeStandalone}}, nil
}

// ReadStatus reports a project's status from its state record plus a
// process-group liveness check.
func (e *Engine) ReadStatus(projectPath string) (rt.Status, error) {
	rec, err := localstate.Load(projectPath)
	if errors.Is(err, localstate.ErrNotRunning) {
		return rt.Status{ProjectPath: projectPath, State: rt.StateStopped}, nil
	}
	if err != nil {
		return rt.Status{}, err
	}
	if rec.Mode != rt.ModeStandalone {
		return rt.Status{}, ErrNotStandaloneMode
	}
	return e.StatusOf(rec), nil
}

// StatusOf reports the live status for an already loaded record, so
// callers holding one (list, the handle) skip the disk round trip.
func (e *Engine) StatusOf(rec localstate.Record) rt.Status {
	return rec.Status(e.groupAlive(rec))
}

// waitHealthy waits for Airflow to answer on its port, and stops waiting if
// the process group it is waiting on has gone.
//
// The health check alone cannot tell "not up yet" from "never coming up", so a
// project whose Airflow dies on import waited out the whole timeout — five
// minutes — and then reported that it had timed out. An Airflow 2 project on a
// Python it cannot run does exactly that, dying in about five seconds, and the
// only thing wrong with the report was that it arrived 295 seconds late and
// described the wait rather than the failure.
//
// So this races the two. The group going is a definite answer where the
// timeout is a guess, and it arrives as fast as the child exits.
func (e *Engine) waitHealthy(ctx context.Context, rec localstate.Record, port string, cfg airflowrt.HealthCheckConfig, logPath string) error {
	ctx, cancel := context.WithCancel(ctx)
	// Stops the health check when this returns early. Buffered below so that
	// goroutine can finish writing even when nobody is left reading.
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- e.health(ctx, port, e.healthTimeout, cfg) }()

	tick := time.NewTicker(exitPollInterval)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if err != nil && ctx.Err() == nil {
				// A real timeout. Say where the output is: the message it
				// carries suggests reading the logs, and until now nothing
				// said which ones or where, and `astro local logs` cannot
				// reach them once the failed start clears the record.
				return fmt.Errorf("%w%s", err, logHint(logPath))
			}
			return err
		case <-tick.C:
			if !e.groupAlive(rec) {
				return fmt.Errorf("Airflow exited while starting%s", logHint(logPath))
			}
		}
	}
}

// logHint names the file the supervisor captured the child's output into, as a
// suffix for an error. Empty when there is no path, so a missing one never
// replaces the failure being reported.
//
// A semicolon rather than a dash because it is rarely the only clause added.
// A start that runs out of time reads "health check timed out after 5m0s —
// Airflow may still be starting", then this, then the CLI's note about the
// variable that lengthens the wait: three clauses, and the em dash is already
// spent on the first. airflowrt used to end its own message by advising a look
// at the logs, which read oddly directly before the sentence naming one.
//
// It takes the path rather than deriving it. Deriving it meant calling
// rt.StateDir, which is only planStateDir's fallback: the plan's own StateDir
// wins when a caller sets one, and that field exists so an embedder can put the
// state somewhere else. Such a caller would have been pointed at a file that
// does not exist, while its real output sat where it had asked for it.
func logHint(logPath string) string {
	if logPath == "" {
		return ""
	}
	return "; its output is in " + logPath
}

// groupAlive reports whether any process in the record's group is still
// reachable. The group, not the master PID: components outlive the master
// during shutdown, and a supervisor leads the group when session-tied.
func (e *Engine) groupAlive(rec localstate.Record) bool {
	pgid := rec.GroupID()
	if pgid <= 0 {
		return false
	}
	return e.kill(-pgid, 0) == nil
}

// killGroup signals the whole process group.
func (e *Engine) killGroup(pgid int, sig syscall.Signal) {
	if pgid > 0 {
		_ = e.kill(-pgid, sig) //nolint:errcheck // best-effort signal to the process group
	}
}

// endGroup ends the record's process group: SIGTERM, a bounded wait, then
// SIGKILL for whatever is still there. Returns once nothing in the group is
// reachable, or once it has done all it can.
//
// Shared by Stop and by the two teardowns on the start path, because one
// SIGTERM is not a stop. `airflow standalone` forwards the signal to the
// scheduler, the api-server and the triggerer, and a component wedged in an
// import — which is a common reason a start never becomes healthy in the
// first place — does not take it. The teardown then removed the record and the
// route and returned, so a group that was still very much alive had nothing
// left naming it: `astro local status` reported nothing running, `astro local
// stop` had nothing to stop, and the port stayed held until somebody found the
// processes by hand. The e2e case that watches a failed start for orphans
// cannot see it: the Airflow it starts takes the signal, and giving a process
// that was always going to exit thirty seconds to do so says nothing about one
// that was not. The unit test alongside it drives a group that refuses.
//
// ctx bounds the grace period rather than the kill. A caller who has already
// been canceled gets the SIGTERM and the SIGKILL back to back, which is what
// Ctrl-C during a stop has always done.
func (e *Engine) endGroup(ctx context.Context, rec localstate.Record) {
	pgid := rec.GroupID()
	if pgid <= 0 || !e.groupAlive(rec) {
		return
	}
	e.killGroup(pgid, syscall.SIGTERM)
	// kill(-pgid, 0) succeeds while any group member remains.
	deadline := time.Now().Add(e.stopTimeout)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		time.Sleep(e.stopPoll)
		if !e.groupAlive(rec) {
			return
		}
	}
	if e.groupAlive(rec) {
		e.killGroup(pgid, syscall.SIGKILL)
		for i := 0; i < killSettlePolls && e.groupAlive(rec); i++ {
			time.Sleep(e.stopPoll)
		}
	}
}

// killSettlePolls bounds the wait for a SIGKILLed group to leave the process
// table: half a second at the production poll interval.
const killSettlePolls = 10

// addRoute registers the project with the local proxy and returns the
// hostname it was registered under, which is not always the one asked for:
// AddRoute qualifies a name another project already holds. Empty when
// registration failed — reported through the callback but never fatal, since
// Airflow is reachable on localhost either way.
func (e *Engine) addRoute(rec localstate.Record, cb rt.Callbacks) string {
	route := proxy.Route{
		Hostname:      rec.Hostname,
		Discriminator: localshared.HostnameDiscriminator(rec.ProjectPath),
		Port:          strconv.Itoa(rec.Port),
		ProjectDir:    rec.ProjectPath,
		PID:           rec.PID,
		Mode:          proxy.RouteModeStandalone,
	}
	if err := e.routes.AddRoute(&route); err != nil {
		if cb.OnLine != nil {
			cb.OnLine(rt.LogLine{
				Component: "system",
				Time:      e.now(),
				Text:      fmt.Sprintf("could not register the proxy route for %s: %s", rec.Hostname, err),
			})
		}
		return ""
	}
	return route.Hostname
}

// recordRegisteredHostname keeps the state record agreeing with the route.
//
// AddRoute qualifies a name another project holds, and the record is what
// `astro local status` prints and what stop deregisters by — a record still
// naming the plain hostname would advertise a URL serving somebody else's
// Airflow and leave this project's route behind on the way out.
func (e *Engine) recordRegisteredHostname(rec *localstate.Record, registered string, cb rt.Callbacks) {
	if registered == "" || registered == rec.Hostname {
		return
	}
	asked := rec.Hostname
	rec.Hostname = registered
	if err := localstate.Save(*rec); err != nil && cb.OnLine != nil {
		cb.OnLine(rt.LogLine{
			Component: "system",
			Time:      e.now(),
			Text: fmt.Sprintf("registered the proxy route as %s because %s is taken, but could not record it: %s",
				registered, asked, err),
		})
	}
}

// airflow is the handle to one standalone Airflow, valid because it was
// built from a state record (Start writes one, Attach reads one).
type airflow struct {
	eng *Engine
	rec localstate.Record
	// env is the environment Stopped built from a plan. Nil on every other
	// handle, whose Run rebuilds it from the record.
	env []string
}

func (a *airflow) Status() (rt.Status, error) {
	return a.eng.StatusOf(a.rec), nil
}

// Stop terminates the process group and removes the route and record.
// It signals and polls the pgid, never just the master PID: `airflow
// standalone` spawns scheduler/api-server/triggerer into the group and the
// master often exits on SIGTERM well before its children finish, so
// watching only the master leaks them (the bug v1's stop and airflowrt's
// StopProcess still have; fixing it there is separate work).
func (a *airflow) Stop(ctx context.Context, opts rt.StopOptions) error {
	e := a.eng
	if opts.Force {
		// Airflow's sqlite runs in WAL mode, so SIGKILL cannot corrupt
		// the database.
		if pgid := a.rec.GroupID(); pgid > 0 && e.groupAlive(a.rec) {
			e.killGroup(pgid, syscall.SIGKILL)
		}
	} else {
		e.endGroup(ctx, a.rec)
	}
	// RemoveRoute drops the daemon too when this was the last route, so the
	// last project to stop leaves no orphan proxy behind.
	errs := []error{
		localshared.RemoveRoute(e.routes, a.rec.Hostname, a.rec.ProjectPath, e.daemon),
		localstate.Remove(a.rec.ProjectPath),
	}
	if opts.Clean {
		errs = append(errs, a.clean())
	}
	return errors.Join(errs...)
}

// clean removes the derived state this engine owns: AIRFLOW_HOME (metadata
// database included), the venv, and the runtime files in the state dir. The
// project's own files are untouched.
func (a *airflow) clean() error {
	return a.eng.Clean(a.rec.ProjectPath)
}

// Clean removes the derived state this engine owns for a project, taking the
// path rather than a record.
//
// The path is all it ever needed — the record was only ever read for
// ProjectPath — and taking it directly is what lets `astro local reset` work on
// a project that is already stopped. A stop removes the record, so the case
// where someone most wants to wipe a corrupt database is exactly the case that
// used to have nothing to attach to.
//
// AIRFLOW_HOME is the project's local Airflow history, and a reset is for
// wiping it, so it goes whoever wrote it: this engine, or a script's run
// through Airflow's own local runs, which keep their history in the same
// folder. So does the home an earlier build kept at legacyStandaloneDir.
//
// The venv is gated, on evidence that standalone ran here: the log file every
// start writes in the state dir, and only a clean removes, or the legacy home,
// which only this engine ever wrote. AIRFLOW_HOME is no longer that evidence,
// since a script's run creates it in a docker-mode project too. The gate is
// there because `astro local check` parses DAGs with the project's own .venv
// interpreter whatever mode Airflow runs in, so deleting it for a docker-mode
// project would break a command that has nothing to do with standalone.
//
// AIRFLOW_HOME is removed at its default location; a plan-supplied override is
// not recorded, so a custom home is the plan builder's to clean once one exists.
func (e *Engine) Clean(projectPath string) error {
	projectPath, err := filepath.Abs(projectPath)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", projectPath, err)
	}
	dir, err := rt.StateDir(projectPath)
	if err != nil {
		return err
	}
	legacyHome := filepath.Join(projectPath, legacyStandaloneDir)
	ranHere, err := anyExists(filepath.Join(dir, logFileName), legacyHome)
	if err != nil {
		return err
	}

	var errs []error
	remove := []string{filepath.Join(projectPath, airflowrt.StandaloneDir), legacyHome}
	if ranHere {
		remove = append(remove, filepath.Join(projectPath, ".venv"))
	}
	for _, p := range remove {
		if rerr := os.RemoveAll(p); rerr != nil {
			errs = append(errs, rerr)
		}
	}
	for _, f := range []string{logFileName, jwtSecretFile} {
		if rerr := os.Remove(filepath.Join(dir, f)); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			errs = append(errs, rerr)
		}
	}
	return errors.Join(errs...)
}

// anyExists reports whether any of paths exists. A path that cannot be checked
// for a reason other than its absence is an error, not a no.
func anyExists(paths ...string) (bool, error) {
	for _, p := range paths {
		_, err := os.Stat(p)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

// Run executes argv inside the project's Airflow environment: the same env
// the Airflow process runs with, venv-activated, so `airflow` and `python`
// resolve to the project venv and share Airflow's metadata DB (v1's
// seven-line Run paired with desktop's ShellEnv).
func (a *airflow) Run(ctx context.Context, argv []string, s rt.Stdio) error {
	if len(argv) == 0 {
		return errors.New("no command given")
	}
	env, err := a.Env()
	if err != nil {
		return err
	}
	bin := airflowrt.ResolveInEnvPath(argv[0], env)
	return a.eng.cmd.Run(ctx, a.rec.ProjectPath, env, s, bin, argv[1:]...)
}

// Env hands out the environment Run and Shell use, for a caller that runs
// its own process in it rather than asking the engine to.
func (a *airflow) Env() ([]string, error) {
	if a.env != nil {
		return a.env, nil
	}
	return a.eng.shellEnv(a.rec)
}

// Shell opens an interactive shell inside the project's Airflow
// environment: the user's login shell when known, else bash.
func (a *airflow) Shell(ctx context.Context, s rt.Stdio) error {
	sh := os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/bash"
	}
	return a.Run(ctx, []string{sh}, s)
}

// uvCacheDir is the embedder's cache when it named one, and the shared
// location under the astro cache root otherwise.
//
// Resolved at Start rather than at construction, like the client itself, so a
// machine whose cache root cannot be resolved still stops and reports status.
// A start on such a machine fails — there is nowhere to download to — which is
// the same thing the old inline CacheRoot call did.
//
// A relative CacheDir is refused rather than joined to something. uv runs with
// its working directory set to the project, so a relative path would quietly
// become one cache per project: the outcome the option exists to prevent, with
// no error and no log line to say so.
func uvCacheDir(opts UVOptions) (string, error) {
	if opts.CacheDir != "" {
		if !filepath.IsAbs(opts.CacheDir) {
			return "", fmt.Errorf("the uv cache directory %q is relative; use an absolute path", opts.CacheDir)
		}
		return opts.CacheDir, nil
	}
	root, err := rt.CacheRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, defaultUVCacheDirName), nil
}

// defaultUVCacheDirName is the shared cache's name under the astro cache root.
// Named so the default has one spelling to test against, and so a change to it
// is visibly a change to where every consumer's downloads live.
const defaultUVCacheDirName = "uv"

// planStateDir resolves the runtime state home: the plan's when set, the
// canonical per-project location otherwise (same fallback as localdocker's
// compose-file placement).
func planStateDir(p rt.Plan, projectPath string) (string, error) {
	if p.StateDir != "" {
		return p.StateDir, nil
	}
	return rt.StateDir(projectPath)
}

// planAirflowHome resolves AIRFLOW_HOME: the plan's when set, the project's
// standalone directory otherwise.
func planAirflowHome(p rt.Plan, projectPath string) string {
	if p.AirflowHome != "" {
		return p.AirflowHome
	}
	return filepath.Join(projectPath, airflowrt.StandaloneDir)
}

// airflowMajor extracts the major version from a plan's Airflow version;
// empty (a minimal plan) means Airflow 3, the only version `astro init`
// scaffolds.
func airflowMajor(version string) string {
	if major, _, _ := strings.Cut(version, "."); major == "2" {
		return "2"
	}
	return "3"
}
