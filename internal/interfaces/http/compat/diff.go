package compat

import "strings"

// Revision diffs, as the monolith computed them: a line diff (LCS after the
// common prefix and suffix) of title, subtitle and body.

type Op struct {
	Op   string `json:"op"`
	Text string `json:"text"`
}

type Diff struct {
	Title    []Op `json:"title"`
	Subtitle []Op `json:"subtitle"`
	Body     []Op `json:"body"`
	Added    int  `json:"added"`
	Removed  int  `json:"removed"`
}

func compare(oldTitle, oldSub, oldBody, title, sub, body string) Diff {
	d := Diff{Title: lines(oldTitle, title), Subtitle: lines(oldSub, sub), Body: lines(oldBody, body)}
	for _, ops := range [][]Op{d.Title, d.Subtitle, d.Body} {
		for _, o := range ops {
			switch o.Op {
			case "+":
				d.Added++
			case "-":
				d.Removed++
			}
		}
	}
	return d
}

// maxCells caps the LCS table; bigger changes fall back to remove-all/add-all.
const maxCells = 4_000_000

func lines(a, b string) []Op {
	x, y := splitLines(a), splitLines(b)
	ops := []Op{}
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		ops = append(ops, Op{"=", x[pre]})
		pre++
	}
	suf := 0
	for suf < len(x)-pre && suf < len(y)-pre && x[len(x)-1-suf] == y[len(y)-1-suf] {
		suf++
	}
	ops = append(ops, middle(x[pre:len(x)-suf], y[pre:len(y)-suf])...)
	for _, l := range x[len(x)-suf:] {
		ops = append(ops, Op{"=", l})
	}
	return ops
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func middle(x, y []string) []Op {
	var ops []Op
	if len(x)*len(y) > maxCells {
		for _, l := range x {
			ops = append(ops, Op{"-", l})
		}
		for _, l := range y {
			ops = append(ops, Op{"+", l})
		}
		return ops
	}
	w := len(y) + 1
	lcs := make([]int32, (len(x)+1)*w)
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
			} else {
				lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(x) && j < len(y) {
		switch {
		case x[i] == y[j]:
			ops = append(ops, Op{"=", x[i]})
			i, j = i+1, j+1
		case lcs[(i+1)*w+j] >= lcs[i*w+j+1]:
			ops = append(ops, Op{"-", x[i]})
			i++
		default:
			ops = append(ops, Op{"+", y[j]})
			j++
		}
	}
	for ; i < len(x); i++ {
		ops = append(ops, Op{"-", x[i]})
	}
	for ; j < len(y); j++ {
		ops = append(ops, Op{"+", y[j]})
	}
	return ops
}
