package app_test

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Endika/tfmutate/internal/app"
	"github.com/Endika/tfmutate/internal/domain"
	"github.com/Endika/tfmutate/internal/operators"
)

const hcl = "v {\n  condition = a == b\n}\nw {\n  condition = c == d\n}\nx {\n  condition = e == f\n}\n"

type fakeRunner struct {
	baseline domain.TestRunResult
	// runErr fails mutant runs only; baselineErr fails the baseline only.
	runErr      error
	baselineErr error
	onBaseline  func()
	baselines   int
	// onRun, when set, runs on each mutant run and may return an error.
	onRun func(ctx context.Context, rep *domain.Replacement) error
	mu    sync.Mutex
	runs  []string
}

func (r *fakeRunner) Run(ctx context.Context, rep *domain.Replacement) (domain.TestRunResult, error) {
	if rep == nil {
		r.mu.Lock()
		r.baselines++
		r.mu.Unlock()
		if r.onBaseline != nil {
			r.onBaseline()
		}
		return r.baseline, r.baselineErr
	}
	r.mu.Lock()
	r.runs = append(r.runs, rep.Text)
	r.mu.Unlock()
	if r.onRun != nil {
		if err := r.onRun(ctx, rep); err != nil {
			return domain.TestRunResult{}, err
		}
	}
	if r.runErr != nil {
		return domain.TestRunResult{}, r.runErr
	}
	return domain.TestRunResult{FailingTests: []domain.TestID{"t::kills"}}, nil
}

type fakeRunners struct {
	mu        sync.Mutex
	creates   []int
	baseline  domain.TestRunResult
	runErr    error
	createErr error
	isolated  bool
	made      []*fakeRunner
	// setup customises the runner created for a worker.
	setup func(worker int, r *fakeRunner)
	// onCreate runs at the start of every Create, before createErr applies.
	onCreate func()
}

func newRunners() *fakeRunners {
	return &fakeRunners{baseline: domain.TestRunResult{Passed: true}}
}

func (f *fakeRunners) Isolated() bool { return f.isolated }

func (f *fakeRunners) Create(_ context.Context, _ string, worker int) (domain.TestRunner, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onCreate != nil {
		f.onCreate()
	}
	if f.createErr != nil {
		return nil, f.createErr
	}
	f.creates = append(f.creates, worker)
	r := &fakeRunner{baseline: f.baseline, runErr: f.runErr}
	if f.setup != nil {
		f.setup(worker, r)
	}
	f.made = append(f.made, r)
	return r, nil
}

type fakeChanges struct {
	lines map[string]map[int]bool
	all   bool
	err   error
}

func (f fakeChanges) ChangedLines(string, string) (map[string]map[int]bool, bool, error) {
	return f.lines, f.all, f.err
}

type equivalents struct {
	set domain.Equivalents
	err error
}

func (e equivalents) Load() (domain.Equivalents, error) { return e.set, e.err }

// source is an in-memory module.
type source struct {
	files, tests               map[string][]byte
	ids                        []domain.TestID
	filesErr, testsErr, idsErr error
}

func (s source) Files(string) (map[string][]byte, error) { return s.files, s.filesErr }
func (s source) Tests(string) (map[string][]byte, error) { return s.tests, s.testsErr }
func (s source) TestIDs(string) ([]domain.TestID, error) { return s.ids, s.idsErr }

func swap() domain.Operator {
	return operators.TokenSwap{Pattern: regexp.MustCompile(` == `), Replacement: " != ", Label: "== -> !="}
}

func svc(text string, r domain.RunnerFactory, c domain.ChangeDetector) app.Service {
	return app.Service{
		Operators:   []domain.Operator{swap()},
		Runners:     r,
		Changes:     c,
		Equivalents: equivalents{},
		Source:      source{files: map[string][]byte{"main.tf": []byte(text)}, ids: []domain.TestID{"t::kills"}},
	}
}

func mutantsOf(t *testing.T, text string) []domain.Mutant {
	t.Helper()
	ms, err := operators.GenerateMutants(map[string][]byte{"main.tf": []byte(text)}, []domain.Operator{swap()})
	if err != nil || len(ms) != 3 {
		t.Fatalf("setup: %v %d", err, len(ms))
	}
	return ms
}

func TestKillsEveryMutant(t *testing.T) {
	for _, jobs := range []int{1, 2, 3} {
		ms := mutantsOf(t, hcl)
		want := domain.Report{Module: "mod", Tests: []domain.TestID{"t::kills"}, Equivalents: nil}
		for _, m := range ms {
			want.Outcomes = append(want.Outcomes, domain.Outcome{Mutant: m, Killed: true, KilledBy: []domain.TestID{"t::kills"}})
		}
		got, err := svc(hcl, newRunners(), fakeChanges{}).Run(context.Background(), "path/to/mod", app.Options{Jobs: jobs})
		if err != nil {
			t.Fatal(err)
		}
		if !equalReports(got, want) {
			t.Fatalf("jobs=%d got %+v want %+v", jobs, got, want)
		}
		if !got.Passed() || len(got.Killed()) != 3 {
			t.Fatalf("jobs=%d: not all killed", jobs)
		}
	}
}

func equalReports(a, b domain.Report) bool {
	if a.Module != b.Module || a.Scope != b.Scope || len(a.Outcomes) != len(b.Outcomes) || len(a.Tests) != len(b.Tests) {
		return false
	}
	for i := range a.Outcomes {
		x, y := a.Outcomes[i], b.Outcomes[i]
		if x.Mutant != y.Mutant || x.Killed != y.Killed || x.TimedOut != y.TimedOut || len(x.KilledBy) != len(y.KilledBy) {
			return false
		}
		for j := range x.KilledBy {
			if x.KilledBy[j] != y.KilledBy[j] {
				return false
			}
		}
	}
	for i := range a.Tests {
		if a.Tests[i] != b.Tests[i] {
			return false
		}
	}
	return len(a.Equivalents) == len(b.Equivalents)
}

func TestAFreeWorkerTakesTheNextPendingMutant(t *testing.T) {
	// Worker 0 is stuck on its first mutant until worker 1 has run two, and
	// worker 1 only starts once worker 0 is stuck. With a fixed split of the
	// three mutants worker 1 would own just one, so the run would never end.
	started, freed := make(chan struct{}), make(chan struct{})
	wait := func(ch chan struct{}, what string) error {
		select {
		case <-ch:
			return nil
		case <-time.After(5 * time.Second):
			return errors.New(what)
		}
	}
	r := newRunners()
	r.setup = func(worker int, fr *fakeRunner) {
		switch worker {
		case 0:
			fr.onRun = func(context.Context, *domain.Replacement) error {
				close(started)
				return wait(freed, "worker 0 was never freed")
			}
		case 1:
			ran := 0
			fr.onRun = func(context.Context, *domain.Replacement) error {
				if err := wait(started, "worker 0 never started"); err != nil {
					return err
				}
				if ran++; ran == 2 {
					close(freed)
				}
				return nil
			}
		}
	}
	rep, err := svc(hcl, r, fakeChanges{}).Run(context.Background(), "mod", app.Options{Jobs: 2})
	if err != nil {
		t.Fatal(err)
	}
	l0, l1 := r.made[0].runs, r.made[1].runs
	if len(l0) != 1 || len(l1) != 2 || len(rep.Outcomes) != 3 {
		t.Fatalf("lanes: %q and %q", l0, l1)
	}
	ran := slices.Concat(l0, l1)
	for _, m := range mutantsOf(t, hcl) {
		if !slices.Contains(ran, m.MutatedText) {
			t.Errorf("mutant %s never ran", m.Description)
		}
	}
	if len(r.creates) != 2 || r.creates[0] != 0 || r.creates[1] != 1 {
		t.Fatalf("creates in order: %v", r.creates)
	}
}

func TestReportsProgressForEveryMutant(t *testing.T) {
	type seen struct{ done, total int }
	var got []seen
	var killed int
	opts := app.Options{Jobs: 3, OnProgress: func(o domain.Outcome, done, total int) {
		got = append(got, seen{done, total})
		if o.Killed {
			killed++
		}
	}}
	if _, err := svc(hcl, newRunners(), fakeChanges{}).Run(context.Background(), "mod", opts); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != (seen{1, 3}) || got[1] != (seen{2, 3}) || got[2] != (seen{3, 3}) || killed != 3 {
		t.Fatalf("progress: %v killed=%d", got, killed)
	}
}

func TestSinceSkipsUnchangedLines(t *testing.T) {
	c := fakeChanges{lines: map[string]map[int]bool{"main.tf": {99: true}}}
	rep, err := svc(hcl, newRunners(), c).Run(context.Background(), "mod", app.Options{Since: "main"})
	if err != nil || len(rep.Outcomes) != 0 || rep.Scope != "main" {
		t.Fatalf("%v %+v", err, rep)
	}
}

func TestSinceKeepsOnlyChangedLines(t *testing.T) {
	c := fakeChanges{lines: map[string]map[int]bool{"main.tf": {2: true, 8: true}, "other.tf": {5: true}}}
	got, err := svc(hcl, newRunners(), c).Select("mod", app.Options{Since: "main"})
	if err != nil || len(got) != 2 || got[0].Line != 2 || got[1].Line != 8 {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestSinceRunsEverythingWhenTestsChanged(t *testing.T) {
	rep, err := svc(hcl, newRunners(), fakeChanges{all: true}).Run(context.Background(), "mod", app.Options{Since: "main"})
	if err != nil || len(rep.Outcomes) != 3 {
		t.Fatalf("%v %d", err, len(rep.Outcomes))
	}
}

func TestEmptySinceIgnoresChangeDetector(t *testing.T) {
	c := fakeChanges{err: errors.New("must not be called")}
	got, err := svc(hcl, newRunners(), c).Select("mod", app.Options{})
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %d", err, len(got))
	}
}

func TestFailingSuiteAborts(t *testing.T) {
	r := newRunners()
	r.baseline = domain.TestRunResult{}
	_, err := svc(hcl, r, fakeChanges{}).Run(context.Background(), "path/mod", app.Options{Jobs: 2})
	if !errors.Is(err, app.ErrBaselineFailed) || errors.Is(err, app.ErrBaselineTimedOut) {
		t.Fatalf("got %v", err)
	}
	if want := "mod: the suite fails without mutations"; err.Error() != want {
		t.Fatalf("got %q want %q", err.Error(), want)
	}
	for _, m := range r.made {
		if len(m.runs) != 0 {
			t.Fatal("mutants ran despite failing baseline")
		}
	}
}

func TestTimedOutSuiteAborts(t *testing.T) {
	r := newRunners()
	r.baseline = domain.TestRunResult{TimedOut: true}
	_, err := svc(hcl, r, fakeChanges{}).Run(context.Background(), "mod", app.Options{})
	if !errors.Is(err, app.ErrBaselineTimedOut) || errors.Is(err, app.ErrBaselineFailed) {
		t.Fatalf("got %v", err)
	}
}

func TestWorkersNeverExceedMutants(t *testing.T) {
	two := "v {\n  condition = a == b\n}\nw {\n  condition = c == d\n}\n"
	for _, tc := range []struct{ jobs, mutants, want int }{{8, 2, 2}, {0, 2, 1}, {-3, 2, 1}, {2, 3, 2}, {1, 3, 1}} {
		text := two
		if tc.mutants == 3 {
			text = hcl
		}
		r := newRunners()
		if _, err := svc(text, r, fakeChanges{}).Run(context.Background(), "mod", app.Options{Jobs: tc.jobs}); err != nil {
			t.Fatal(err)
		}
		if len(r.creates) != tc.want {
			t.Fatalf("%+v: %d creates", tc, len(r.creates))
		}
	}
}

func TestNoMutantsCreatesNoRunner(t *testing.T) {
	r := newRunners()
	eq := domain.Equivalents{{Module: "m"}: {}}
	s := svc("a {\n}\n", r, fakeChanges{})
	s.Equivalents = equivalents{set: eq}
	rep, err := s.Run(context.Background(), "x/mod", app.Options{Jobs: 4, Since: "main"})
	if err != nil || len(r.creates) != 0 || len(rep.Outcomes) != 0 {
		t.Fatalf("%v %v %d", err, r.creates, len(rep.Outcomes))
	}
	if rep.Module != "mod" || rep.Scope != "main" || len(rep.Tests) != 1 || len(rep.Equivalents) != 1 {
		t.Fatalf("%+v", rep)
	}
}

func TestMutantRunErrorAbortsAndStopsSiblingLanes(t *testing.T) {
	boom := errors.New("boom")
	r := newRunners()
	r.setup = func(worker int, fr *fakeRunner) {
		fr.onRun = func(ctx context.Context, _ *domain.Replacement) error {
			if worker == 1 {
				return boom
			}
			<-ctx.Done() // lane 0 stays busy until the failure cancels the run
			return ctx.Err()
		}
	}
	rep, err := svc(hcl, r, fakeChanges{}).Run(context.Background(), "mod", app.Options{Jobs: 2})
	if !errors.Is(err, boom) || errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if want := "mod: main.tf:"; err.Error()[:len(want)] != want {
		t.Fatalf("prefix: %q", err.Error())
	}
	if rep.Module != "" || rep.Outcomes != nil || rep.Tests != nil {
		t.Fatalf("want empty report, got %+v", rep)
	}
	if len(r.made[1].runs) != 1 || len(r.made[0].runs) > 1 {
		t.Fatalf("lane 0 must not reach its second mutant: %q %q", r.made[0].runs, r.made[1].runs)
	}
}

func TestBaselineRunErrorIsReturned(t *testing.T) {
	boom := errors.New("boom")
	r := newRunners()
	r.setup = func(_ int, fr *fakeRunner) { fr.baselineErr = boom }
	_, err := svc(hcl, r, fakeChanges{}).Run(context.Background(), "mod", app.Options{})
	if !errors.Is(err, boom) || errors.Is(err, app.ErrBaselineFailed) {
		t.Fatalf("got %v", err)
	}
}

func TestCancelledDuringBaselineIsNotABaselineFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRunners()
	r.baseline = domain.TestRunResult{} // a killed process group looks like a failed suite
	r.setup = func(_ int, fr *fakeRunner) { fr.onBaseline = cancel }
	rep, err := svc(hcl, r, fakeChanges{}).Run(ctx, "mod", app.Options{})
	if !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil || errors.Is(err, app.ErrBaselineFailed) || len(rep.Outcomes) != 0 {
		t.Fatalf("got %v", err)
	}
}

func TestCancelledDuringCreateWithCreateErrorReturnsCtxErr(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRunners()
	r.onCreate = cancel
	r.createErr = errors.New("signal: killed")
	_, err := svc(hcl, r, fakeChanges{}).Run(ctx, "mod", app.Options{})
	if !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil {
		t.Fatalf("got %v", err)
	}
}

func TestCancelledDuringCreateStopsBeforeBaseline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRunners()
	r.setup = func(_ int, fr *fakeRunner) {
		cancel()
		fr.baseline = domain.TestRunResult{}
	}
	_, err := svc(hcl, r, fakeChanges{}).Run(ctx, "mod", app.Options{Jobs: 2})
	if !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil {
		t.Fatalf("got %v", err)
	}
	if r.made[0].baselines != 0 {
		t.Fatal("baseline ran after cancellation")
	}
}

func TestCancelledMidRunReturnsCtxErrWithoutProgress(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRunners()
	r.setup = func(_ int, fr *fakeRunner) {
		fr.onRun = func(ctx context.Context, _ *domain.Replacement) error {
			cancel()
			return ctx.Err()
		}
	}
	calls := 0
	_, err := svc(hcl, r, fakeChanges{}).Run(ctx, "mod", app.Options{OnProgress: func(domain.Outcome, int, int) { calls++ }})
	if !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil || calls != 0 {
		t.Fatalf("got %v, %d progress calls", err, calls)
	}
	if n := len(r.made[0].runs); n != 1 {
		t.Fatalf("%d runs after cancel, want 1", n)
	}
}

func TestNoProgressAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := newRunners()
	r.setup = func(_ int, fr *fakeRunner) {
		fr.onRun = func(context.Context, *domain.Replacement) error { cancel(); return nil }
	}
	calls := 0
	_, err := svc(hcl, r, fakeChanges{}).Run(ctx, "mod", app.Options{OnProgress: func(domain.Outcome, int, int) { calls++ }})
	if !errors.Is(err, context.Canceled) || errors.Unwrap(err) != nil || calls != 0 {
		t.Fatalf("got %v, %d progress calls", err, calls)
	}
}

func TestCreateErrorIsReturned(t *testing.T) {
	boom := errors.New("boom")
	r := newRunners()
	r.createErr = boom
	if _, err := svc(hcl, r, fakeChanges{}).Run(context.Background(), "mod", app.Options{}); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

func TestCancelledContextReturnsCtxErr(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := newRunners()
	_, err := svc(hcl, r, fakeChanges{}).Run(ctx, "mod", app.Options{Jobs: 2})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if len(r.creates) != 0 {
		t.Fatalf("runners created after cancellation: %v", r.creates)
	}
}

func TestDependencyErrorsAreReturned(t *testing.T) {
	boom := errors.New("boom")
	cases := map[string]func(*app.Service){
		"read": func(s *app.Service) { s.Source = source{filesErr: boom} },
		"tests": func(s *app.Service) {
			s.Source = source{files: map[string][]byte{"main.tf": []byte(hcl)}, idsErr: boom}
		},
		"equiv": func(s *app.Service) { s.Equivalents = equivalents{err: boom} },
		"since": func(s *app.Service) { s.Changes = fakeChanges{err: boom} },
	}
	for name, mod := range cases {
		s := svc(hcl, newRunners(), fakeChanges{})
		mod(&s)
		if _, err := s.Run(context.Background(), "mod", app.Options{Since: "main"}); !errors.Is(err, boom) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}

func TestSelectPropagatesGenerationError(t *testing.T) {
	if _, err := svc("v {\n  condition = (\n}\n", newRunners(), fakeChanges{}).Select("mod", app.Options{}); err == nil {
		t.Fatal("want error for unparsable HCL")
	}
}

func svcFiles(files map[string]string, c domain.ChangeDetector) app.Service {
	s := svc("", newRunners(), c)
	out := map[string][]byte{}
	for k, v := range files {
		out[k] = []byte(v)
	}
	s.Source = source{files: out, ids: []domain.TestID{"t::kills"}}
	return s
}

func TestFilesKeepsOnlyListedFiles(t *testing.T) {
	s := svcFiles(map[string]string{"a.tf": hcl, "b.tf": hcl, "c.tf": hcl}, fakeChanges{})
	got, err := s.Select("mod", app.Options{Files: []string{"a.tf", "c.tf"}})
	if err != nil || len(got) != 6 {
		t.Fatalf("%v %d", err, len(got))
	}
	for _, m := range got {
		if m.File == "b.tf" {
			t.Fatalf("b.tf not requested: %+v", m)
		}
	}
}

func TestFilesIsAppliedAfterSince(t *testing.T) {
	c := fakeChanges{lines: map[string]map[int]bool{"a.tf": {2: true}, "b.tf": {2: true, 5: true}}}
	s := svcFiles(map[string]string{"a.tf": hcl, "b.tf": hcl}, c)
	got, err := s.Select("mod", app.Options{Since: "main", Files: []string{"b.tf"}})
	if err != nil || len(got) != 2 || got[0].File != "b.tf" || got[0].Line != 2 || got[1].Line != 5 {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestFilesWithSinceAllStillFilters(t *testing.T) {
	s := svcFiles(map[string]string{"a.tf": hcl, "b.tf": hcl}, fakeChanges{all: true})
	got, err := s.Select("mod", app.Options{Since: "main", Files: []string{"a.tf"}})
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %d", err, len(got))
	}
}

func TestFilesRejectsUnknownNames(t *testing.T) {
	s := svcFiles(map[string]string{"a.tf": hcl}, fakeChanges{})
	for _, name := range []string{"nope.tf", "tests/x.tftest.hcl", "sub/a.tf"} {
		_, err := s.Select("mod", app.Options{Files: []string{"a.tf", name}})
		if !errors.Is(err, app.ErrUnknownFile) ||
			!strings.Contains(err.Error(), "mod: unknown file: "+name+" (not a top-level .tf file of the module)") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestFilesUnknownFailsRunBeforeAnyWork(t *testing.T) {
	r := newRunners()
	s := svcFiles(map[string]string{"a.tf": hcl}, fakeChanges{})
	s.Runners = r
	_, err := s.Run(context.Background(), "mod", app.Options{Files: []string{"zz.tf"}})
	if !errors.Is(err, app.ErrUnknownFile) || len(r.creates) != 0 {
		t.Fatalf("%v", err)
	}
}

// memCache is an in-memory VerdictCache that records what is stored.
type memCache struct {
	mu      sync.Mutex
	data    map[string]domain.Verdict
	putErr  error
	puts    []string
	getKeys []string
}

func newMemCache() *memCache { return &memCache{data: map[string]domain.Verdict{}} }

func (c *memCache) Get(k string) (domain.Verdict, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.getKeys = append(c.getKeys, k)
	v, ok := c.data[k]
	return v, ok
}

func (c *memCache) Put(k string, v domain.Verdict) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.putErr != nil {
		return c.putErr
	}
	c.puts = append(c.puts, k)
	c.data[k] = v
	return nil
}

type fakeFingerprint struct {
	fp  string
	err error
}

func (f fakeFingerprint) Fingerprint(string) (string, error) { return f.fp, f.err }

type fakeVersion struct {
	v     string
	err   error
	calls *int
}

func (f fakeVersion) Version(context.Context) (string, error) {
	if f.calls != nil {
		*f.calls++
	}
	return f.v, f.err
}

func cached(s app.Service, c domain.VerdictCache) app.Service {
	s.Cache = &app.Cache{
		Verdicts: c, Fingerprinter: fakeFingerprint{fp: "fp"}, Versioner: fakeVersion{v: "1.9"},
	}
	return s
}

func keyOf(m domain.Mutant, matrix bool) string {
	return domain.CacheKey(domain.CacheContext{ModuleFingerprint: "fp", ToolVersion: "1.9", Matrix: matrix}, m)
}

func TestCacheAllCachedCreatesNoRunnerAndNoBaseline(t *testing.T) {
	ms := mutantsOf(t, hcl)
	c := newMemCache()
	for i, m := range ms {
		c.data[keyOf(m, false)] = domain.Verdict{Killed: i != 1, KilledBy: []domain.TestID{domain.NewTestID("t", "c"+string(rune('0'+i)))}}
	}
	r := newRunners()
	var lines []domain.Outcome
	rep, err := cached(svc(hcl, r, fakeChanges{}), c).Run(context.Background(), "mod", app.Options{
		Jobs: 3, OnProgress: func(o domain.Outcome, _, _ int) { lines = append(lines, o) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.creates) != 0 || len(c.puts) != 0 {
		t.Errorf("creates %v, puts %v", r.creates, c.puts)
	}
	if len(rep.Outcomes) != 3 || len(rep.Cached()) != 3 || len(lines) != 3 {
		t.Fatalf("outcomes %d cached %d progress %d", len(rep.Outcomes), len(rep.Cached()), len(lines))
	}
	for i, o := range rep.Outcomes {
		if o.Mutant != ms[i] || o.Killed != (i != 1) || o.TimedOut || len(o.KilledBy) != 1 || !o.Cached {
			t.Errorf("outcome %d: %+v", i, o)
		}
	}
	if len(rep.Survivors()) != 1 {
		t.Errorf("survivors: %v", rep.Survivors())
	}
}

func TestCacheAllCachedNeedsNoBaselineEvenIfItWouldFail(t *testing.T) {
	ms := mutantsOf(t, hcl)
	c := newMemCache()
	for _, m := range ms {
		c.data[keyOf(m, false)] = domain.Verdict{Killed: true}
	}
	r := newRunners()
	r.baseline = domain.TestRunResult{Passed: false}
	r.createErr = errors.New("no terraform")
	if _, err := cached(svc(hcl, r, fakeChanges{}), c).Run(context.Background(), "mod", app.Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestCacheHalfCachedRunsOnlyPendingAndStoresThem(t *testing.T) {
	ms := mutantsOf(t, hcl)
	c := newMemCache()
	c.data[keyOf(ms[0], false)] = domain.Verdict{Killed: true, KilledBy: []domain.TestID{"t::old"}}
	c.data[keyOf(ms[2], false)] = domain.Verdict{Killed: false}
	r := newRunners()
	var progress []string
	rep, err := cached(svc(hcl, r, fakeChanges{}), c).Run(context.Background(), "mod", app.Options{
		Jobs: 4, OnProgress: func(o domain.Outcome, _, total int) {
			progress = append(progress, strings.Join([]string{o.Mutant.Location(), map[bool]string{true: "c", false: "r"}[o.Cached]}, " "))
			if total != 3 {
				t.Errorf("total %d", total)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// One pending mutant: one worker, a baseline, one mutant run.
	if len(r.creates) != 1 || r.made[0].baselines != 1 || len(r.made[0].runs) != 1 || r.made[0].runs[0] != ms[1].MutatedText {
		t.Fatalf("creates %v, runs %v", r.creates, r.made[0].runs)
	}
	if !slices.Equal(c.puts, []string{keyOf(ms[1], false)}) {
		t.Errorf("puts %v", c.puts)
	}
	if v := c.data[keyOf(ms[1], false)]; !v.Killed || !slices.Equal(v.KilledBy, []domain.TestID{"t::kills"}) {
		t.Errorf("stored %+v", v)
	}
	if got := []bool{rep.Outcomes[0].Cached, rep.Outcomes[1].Cached, rep.Outcomes[2].Cached}; !slices.Equal(got, []bool{true, false, true}) {
		t.Errorf("cached flags %v", got)
	}
	if rep.Outcomes[0].KilledBy[0] != "t::old" || rep.Outcomes[2].Killed || !rep.Outcomes[1].Killed {
		t.Errorf("outcomes %+v", rep.Outcomes)
	}
	if len(progress) != 3 {
		t.Errorf("progress %v", progress)
	}
}

func TestCachePendingStillFailsOnBadBaseline(t *testing.T) {
	ms := mutantsOf(t, hcl)
	c := newMemCache()
	c.data[keyOf(ms[0], false)] = domain.Verdict{Killed: true}
	r := newRunners()
	r.baseline = domain.TestRunResult{Passed: false}
	_, err := cached(svc(hcl, r, fakeChanges{}), c).Run(context.Background(), "mod", app.Options{})
	if !errors.Is(err, app.ErrBaselineFailed) || len(c.puts) != 0 {
		t.Fatalf("%v puts %v", err, c.puts)
	}
}

func TestCacheColdRunThenWarmRunIsAllCached(t *testing.T) {
	c := newMemCache()
	r := newRunners()
	s := cached(svc(hcl, r, fakeChanges{}), c)
	cold, err := s.Run(context.Background(), "mod", app.Options{Jobs: 2})
	if err != nil || len(c.puts) != 3 || len(cold.Cached()) != 0 {
		t.Fatalf("%v puts %v", err, c.puts)
	}
	r2 := newRunners()
	s.Runners = r2
	warm, err := s.Run(context.Background(), "mod", app.Options{Jobs: 2})
	if err != nil || len(r2.creates) != 0 || len(warm.Cached()) != 3 {
		t.Fatalf("%v creates %v", err, r2.creates)
	}
	for i := range cold.Outcomes {
		w := warm.Outcomes[i]
		w.Cached = false
		if !slices.Equal(w.KilledBy, cold.Outcomes[i].KilledBy) || w.Killed != cold.Outcomes[i].Killed {
			t.Errorf("outcome %d differs: %+v vs %+v", i, warm.Outcomes[i], cold.Outcomes[i])
		}
	}
}

func TestCacheTimedOutIsNotStored(t *testing.T) {
	c := newMemCache()
	timeouts := &timeoutRunners{inner: newRunners()}
	rep, err := cached(svc(hcl, timeouts, fakeChanges{}), c).Run(context.Background(), "mod", app.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.TimedOut()) != 3 || len(c.puts) != 0 {
		t.Errorf("timed out %d puts %v", len(rep.TimedOut()), c.puts)
	}
}

// timeoutRunners makes every mutant run time out; the baseline passes.
type timeoutRunners struct{ inner *fakeRunners }

func (f *timeoutRunners) Create(ctx context.Context, m string, w int) (domain.TestRunner, error) {
	r, err := f.inner.Create(ctx, m, w)
	return timeoutRunner{r}, err
}

func (f *timeoutRunners) Isolated() bool { return f.inner.Isolated() }

type timeoutRunner struct{ domain.TestRunner }

func (r timeoutRunner) Run(ctx context.Context, rep *domain.Replacement) (domain.TestRunResult, error) {
	if rep == nil {
		return r.TestRunner.Run(ctx, rep)
	}
	return domain.TestRunResult{TimedOut: true}, nil
}

func TestCachePutErrorWarnsAndDoesNotAbort(t *testing.T) {
	c := newMemCache()
	c.putErr = errors.New("disk full")
	var warnings []error
	rep, err := cached(svc(hcl, newRunners(), fakeChanges{}), c).Run(context.Background(), "mod", app.Options{
		OnWarning: func(e error) { warnings = append(warnings, e) },
	})
	if err != nil || len(rep.Outcomes) != 3 || !rep.Passed() {
		t.Fatalf("%v", err)
	}
	if len(warnings) != 1 || !errors.Is(warnings[0], c.putErr) || !strings.Contains(warnings[0].Error(), "main.tf:") {
		t.Errorf("warnings %v", warnings)
	}
	// Without a warning callback it is silent, still not an error.
	if _, err := cached(svc(hcl, newRunners(), fakeChanges{}), c).Run(context.Background(), "mod", app.Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestCacheKeyDependsOnMatrixModeFingerprintAndVersion(t *testing.T) {
	ms := mutantsOf(t, hcl)
	run := func(s app.Service, opts app.Options) *memCache {
		c := newMemCache()
		c.data[keyOf(ms[0], false)] = domain.Verdict{Killed: true}
		c.data[keyOf(ms[1], false)] = domain.Verdict{Killed: true}
		c.data[keyOf(ms[2], false)] = domain.Verdict{Killed: true}
		cache := *s.Cache
		cache.Verdicts = c
		s.Cache = &cache
		if _, err := s.Run(context.Background(), "mod", opts); err != nil {
			t.Fatal(err)
		}
		return c
	}
	base := cached(svc(hcl, newRunners(), fakeChanges{}), nil)
	if c := run(base, app.Options{}); len(c.puts) != 0 {
		t.Errorf("same context should hit: %v", c.puts)
	}
	isolated := newRunners()
	isolated.isolated = true
	matrix := base
	matrix.Runners = isolated
	if c := run(matrix, app.Options{}); len(c.puts) != 3 {
		t.Errorf("an isolated run must not reuse verdicts: %v", c.puts)
	}
	other := base
	fingerprinted := *base.Cache
	fingerprinted.Fingerprinter = fakeFingerprint{fp: "changed test"}
	other.Cache = &fingerprinted
	if c := run(other, app.Options{}); len(c.puts) != 3 {
		t.Errorf("a changed module must not reuse verdicts: %v", c.puts)
	}
	other = base
	versioned := *base.Cache
	versioned.Versioner = fakeVersion{v: "1.10"}
	other.Cache = &versioned
	if c := run(other, app.Options{}); len(c.puts) != 3 {
		t.Errorf("a new terraform must not reuse verdicts: %v", c.puts)
	}
}

func TestCacheVersionOnlyComputedWhenThereAreMutants(t *testing.T) {
	calls := 0
	s := cached(svc("# no conditions here\n", newRunners(), fakeChanges{}), newMemCache())
	s.Cache.Versioner = fakeVersion{v: "1", calls: &calls}
	if _, err := s.Run(context.Background(), "mod", app.Options{}); err != nil || calls != 0 {
		t.Fatalf("%v calls %d", err, calls)
	}
	s = cached(svc(hcl, newRunners(), fakeChanges{}), newMemCache())
	s.Cache.Versioner = fakeVersion{v: "1", calls: &calls}
	if _, err := s.Run(context.Background(), "mod", app.Options{}); err != nil || calls != 1 {
		t.Fatalf("%v calls %d", err, calls)
	}
}

func TestCacheFingerprintAndVersionErrorsAreReturnedBeforeAnyWork(t *testing.T) {
	boom := errors.New("boom")
	r := newRunners()
	s := cached(svc(hcl, r, fakeChanges{}), newMemCache())
	s.Cache.Fingerprinter = fakeFingerprint{err: boom}
	if _, err := s.Run(context.Background(), "mod", app.Options{}); !errors.Is(err, boom) || !strings.Contains(err.Error(), "mod") {
		t.Errorf("fingerprint: %v", err)
	}
	s = cached(svc(hcl, r, fakeChanges{}), newMemCache())
	s.Cache.Versioner = fakeVersion{err: boom}
	if _, err := s.Run(context.Background(), "mod", app.Options{}); !errors.Is(err, boom) || !strings.Contains(err.Error(), "terraform version") {
		t.Errorf("version: %v", err)
	}
	if len(r.creates) != 0 {
		t.Errorf("workers created: %v", r.creates)
	}
}

func TestCacheVersionErrorUnderCancellationReturnsCtxErr(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := cached(svc(hcl, newRunners(), fakeChanges{}), newMemCache())
	s.Cache.Versioner = cancellingVersion{cancel}
	if _, err := s.Run(ctx, "mod", app.Options{}); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

type cancellingVersion struct{ cancel func() }

func (c cancellingVersion) Version(context.Context) (string, error) {
	c.cancel()
	return "", errors.New("killed")
}

func TestCacheNoProgressForCachedMutantsAfterCancellation(t *testing.T) {
	ms := mutantsOf(t, hcl)
	c := newMemCache()
	for _, m := range ms {
		c.data[keyOf(m, false)] = domain.Verdict{Killed: true}
	}
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	_, err := cached(svc(hcl, newRunners(), fakeChanges{}), c).Run(ctx, "mod", app.Options{
		OnProgress: func(domain.Outcome, int, int) { n++; cancel() },
	})
	if !errors.Is(err, context.Canceled) || n != 1 {
		t.Errorf("err %v, progress calls %d", err, n)
	}
}

func TestInvalidMutantIsReportedAndCachedAsInvalid(t *testing.T) {
	ms := mutantsOf(t, hcl)
	r := newRunners()
	c := newMemCache()
	s := cached(svc(hcl, r, fakeChanges{}), c)
	// Mutant 1 is broken; the others are killed by a test.
	s.Runners = invalidRunners{inner: r, text: ms[1].MutatedText}
	rep, err := s.Run(context.Background(), "mod", app.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Invalid()) != 1 || len(rep.Killed()) != 2 || len(rep.Survivors()) != 0 || !rep.Passed() {
		t.Fatalf("%+v", rep.Outcomes)
	}
	if v := c.data[keyOf(ms[1], false)]; !v.Invalid || v.Killed || len(v.KilledBy) != 0 {
		t.Errorf("stored %+v", v)
	}
	// A second run reads Invalid back from the cache without running anything.
	r2 := newRunners()
	rep, err = cached(svc(hcl, r2, fakeChanges{}), c).Run(context.Background(), "mod", app.Options{})
	if err != nil || len(r2.creates) != 0 {
		t.Fatalf("%v %v", err, r2.creates)
	}
	if inv := rep.Invalid(); len(inv) != 1 || !inv[0].Cached || inv[0].Killed {
		t.Errorf("%+v", rep.Outcomes)
	}
}

// invalidRunners wraps fakeRunners; its runners report Invalid for one mutated text.
type invalidRunners struct {
	inner *fakeRunners
	text  string
}

func (f invalidRunners) Create(ctx context.Context, m string, w int) (domain.TestRunner, error) {
	r, err := f.inner.Create(ctx, m, w)
	return invalidRunner{r, f.text}, err
}

func (f invalidRunners) Isolated() bool { return f.inner.Isolated() }

type invalidRunner struct {
	domain.TestRunner
	text string
}

func (r invalidRunner) Run(ctx context.Context, rep *domain.Replacement) (domain.TestRunResult, error) {
	if rep != nil && rep.Text == r.text {
		return domain.TestRunResult{Invalid: true}, nil
	}
	return r.TestRunner.Run(ctx, rep)
}
