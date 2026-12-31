package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// COMMENT_MARKER_GO_TOP: Single-file Go fixture exercising interfaces, embedded structs, closures, tags
type Evaluator interface {
	ComputeScore(multiplier int) int
	Label() string
}

type BaseMeta struct {
	OwnerTag string `json:"owner_tag"`
	Revision int    `json:"revision"`
}

type WorkPackage struct {
	BaseMeta
	WeightVal int `json:"weight_val"`
}

/* COMMENT_MARKER_GO_METHOD:
   Implements Evaluator interface for WorkPackage */
func (w WorkPackage) ComputeScore(multiplier int) int {
	return (w.WeightVal + w.Revision) * multiplier
}

func (w WorkPackage) Label() string {
	return fmt.Sprintf("%s-r%d", w.OwnerTag, w.Revision)
}

func makeStepClosure(seedOffset int) func(int) int {
	running := seedOffset
	return func(delta int) int {
		running += delta
		return running
	}
}

func recursiveSum(n int) int {
	if n <= 0 {
		return 0
	}
	return n + recursiveSum(n-1)
}

type OutputPayload struct {
	Mode      string `json:"mode"`
	Label     string `json:"label"`
	Score     int    `json:"score"`
	Series    int    `json:"series"`
	ClosureV  int    `json:"closure_v"`
	MetaOwner string `json:"meta_owner"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--fail" {
		fmt.Fprintln(os.Stderr, "ERR_GO_FORCED_FAILURE: requested failure")
		os.Exit(7)
	}

	modeName := "normal"
	if len(os.Args) > 1 {
		modeName = os.Args[1]
	}

	pkg := WorkPackage{
		BaseMeta:  BaseMeta{OwnerTag: "core-team", Revision: 3},
		WeightVal: 19,
	}
	var ev Evaluator = pkg

	stepper := makeStepClosure(10)
	_ = stepper(4)
	finalClosure := stepper(8)

	out := OutputPayload{
		Mode:      modeName,
		Label:     ev.Label(),
		Score:     ev.ComputeScore(5),
		Series:    recursiveSum(9),
		ClosureV:  finalClosure,
		MetaOwner: pkg.OwnerTag,
	}
	raw, err := json.Marshal(out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("GO_SINGLE_OUT:%s\n", string(raw))
}
