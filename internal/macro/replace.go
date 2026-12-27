package macro

// ReplaceCmd makes every action line that is exactly from read to, and returns how many there were.
func (f *File) ReplaceCmd(from, to string) int {
	n := 0
	for _, m := range f.Macros {
		n += replaceCmd(m.Steps, from, to)
	}
	return n
}

// ReplaceCmd does the same in the loaded macros. Unlike Load it stops none that is running.
func (e *Engine) ReplaceCmd(from, to string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, m := range e.macros {
		replaceCmd(m.Steps, from, to)
	}
}

func replaceCmd(steps []Step, from, to string) int {
	n := 0
	for i := range steps {
		if steps[i].Type == StepCmd && steps[i].Cmd == from {
			steps[i].Cmd = to
			n++
		}
		n += replaceCmd(steps[i].Steps, from, to)
	}
	return n
}
