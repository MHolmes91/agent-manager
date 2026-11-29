package presentation

import "sync"

// LineMemo keeps lines painted for recent frames, keyed by everything that
// went into painting them. Most rows of a frame are the rows of the frame
// before it, so the next frame finds them here instead of measuring and
// filling them again. It holds two generations: a line read from the old one
// moves to the young one, and when the young one fills, the old one is
// dropped, so a line no frame asks for leaves within two turns. The zero
// value is ready, and safe from several goroutines.
type LineMemo[K comparable] struct {
	mu         sync.Mutex
	young, old map[K]string
}

// lineMemoGeneration is a few frames of a tall terminal's distinct rows.
const lineMemoGeneration = 512

func (m *LineMemo[K]) Get(key K) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if line, kept := m.young[key]; kept {
		return line, true
	}
	line, kept := m.old[key]
	if kept {
		m.keep(key, line)
	}
	return line, kept
}

func (m *LineMemo[K]) Put(key K, line string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keep(key, line)
}

func (m *LineMemo[K]) keep(key K, line string) {
	if len(m.young) >= lineMemoGeneration {
		m.old, m.young = m.young, nil
	}
	if m.young == nil {
		m.young = make(map[K]string, lineMemoGeneration)
	}
	m.young[key] = line
}
