package main

import (
	"crypto/sha256"
	"fmt"
	"go/build/constraint"
)

type decision struct{ tag, low, high string }
type pair struct {
	and  bool
	a, b string
}
type decisions struct {
	nodes map[string]decision
	pairs map[pair]string
}

func (d *decisions) node(tag, low, high string) string {
	if low == high {
		return low
	}
	var key string
	switch {
	case low == "0" && high == "1":
		key = tag
	case low == "1" && high == "0":
		key = "!" + tag
	default:
		key = fmt.Sprintf("bdd:%x", sha256.Sum256([]byte(tag+"\x00"+low+"\x00"+high)))
	}

	if key == tag {
		key = "+" + key
	}
	d.nodes[key] = decision{tag, low, high}
	return key
}

func (d *decisions) join(and bool, a, b string) string {
	if a == b {
		return a
	}
	identity, absorbing := "0", "1"
	if and {
		identity, absorbing = absorbing, identity
	}
	switch {
	case a == identity:
		return b
	case b == identity:
		return a
	case a == absorbing || b == absorbing:
		return absorbing
	}
	if a > b {
		a, b = b, a
	}
	k := pair{and, a, b}
	if got, ok := d.pairs[k]; ok {
		return got
	}
	x, y := d.nodes[a], d.nodes[b]
	tag := min(x.tag, y.tag)
	al, ah, bl, bh := a, a, b, b
	if x.tag == tag {
		al, ah = x.low, x.high
	}
	if y.tag == tag {
		bl, bh = y.low, y.high
	}
	got := d.node(tag, d.join(and, al, bl), d.join(and, ah, bh))
	d.pairs[k] = got
	return got
}

func (d *decisions) expr(e constraint.Expr, invert bool) string {
	switch v := e.(type) {
	case *constraint.TagExpr:
		if invert {
			return d.node(v.Tag, "1", "0")
		}
		return d.node(v.Tag, "0", "1")
	case *constraint.NotExpr:
		return d.expr(v.X, !invert)
	case *constraint.AndExpr:
		return d.join(!invert, d.expr(v.X, invert), d.expr(v.Y, invert))
	case *constraint.OrExpr:
		return d.join(invert, d.expr(v.X, invert), d.expr(v.Y, invert))
	}
	panic("unknown go/build/constraint expression")
}
