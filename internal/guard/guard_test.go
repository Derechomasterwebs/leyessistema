package guard

import "testing"

func TestClassify(t *testing.T) {
	lvl, _ := Classify(45, 2000, 5000)
	if lvl != LevelNormal {
		t.Fatalf("expected normal, got %s", lvl)
	}
	lvl, _ = Classify(80, 900, 5000)
	if lvl != LevelPressure {
		t.Fatalf("expected pressure on high mem, got %s", lvl)
	}
	lvl, _ = Classify(40, 2000, 800)
	if lvl != LevelPressure {
		t.Fatalf("expected pressure on low disk, got %s", lvl)
	}
	lvl, _ = Classify(91, 120, 5000)
	if lvl != LevelCritical {
		t.Fatalf("expected critical on mem, got %s", lvl)
	}
	lvl, _ = Classify(40, 2000, 250)
	if lvl != LevelCritical {
		t.Fatalf("expected critical on disk, got %s", lvl)
	}
}

func TestGuardSample(t *testing.T) {
	g := New(".")
	s := g.Sample()
	if s.Level == "" || s.Goroutines <= 0 || s.UpdatedAt == "" {
		t.Fatalf("unexpected sample snapshot: %+v", s)
	}
}
