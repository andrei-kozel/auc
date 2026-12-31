package auction

import (
	"fmt"
	"reflect"
	"testing"
)

// TestNeedsActorParticipantMatchesDecide guards NeedsActorParticipant against drift: over
// random states and commands (plus undo of random events), a command it says does not need
// the participant decides identically with ActorParticipantID empty and set.
func TestNeedsActorParticipantMatchesDecide(t *testing.T) {
	decideWith := func(h *harness, actor Actor, cmd Command, pid string) (Decision, error) {
		ctx := h.ctx(actor)
		ids := 0
		ctx.NewID = func() string { ids++; return fmt.Sprintf("n-%d", ids) }
		ctx.ActorParticipantID = pid
		ctx.Random = seededRandom(42) // the same draws in both runs
		return DecideCommand(h.state, cmd, ctx)
	}
	seen := map[string]bool{}
	differed := false
	for seed := range uint64(60) {
		g := newGenerator(t, seed+77)
		g.withEnd = seed%3 == 0
		for step := range 80 {
			g.maybeInject()
			actor, cmd := g.command()
			if refs := ParticipantRefs(cmd); refs != nil {
				cmd = BindParticipants(cmd, []string{"p-" + refs[0].Key})
			}
			cmds := []Command{cmd}
			if len(g.h.log) > 1 && g.rng.IntN(3) == 0 {
				cmds = append(cmds, Undo{Seqs: []int64{g.h.log[g.rng.IntN(len(g.h.log))].Seq}})
			}
			if step == 40 {
				// Not drawn by the generator yet (M4 PR 10 extends it); added without touching
				// the random stream, so the other property tests keep their sequences.
				cmds = append(cmds, Rollback{ToSeq: 1, SeenSeq: g.h.state.Seq},
					WheelStart{Format: "battle"}, WheelCancel{}, WheelExclude{Out: true}, WheelSeal{})
			}
			for _, c := range cmds {
				seen[commandName(c)] = true
				d1, err1 := decideWith(g.h, actor, c, "p-self")
				d2, err2 := decideWith(g.h, actor, c, "")
				same := reflect.DeepEqual(d1, d2) && reflect.DeepEqual(err1, err2)
				if !NeedsActorParticipant(c) && !same {
					t.Fatalf("seed %d step %d: %s decides differently without the actor's participant\n%+v %v\n%+v %v",
						seed, step, commandName(c), d1, err1, d2, err2)
				}
				differed = differed || !same
			}
			_, _ = g.h.try(actor, cmd)
		}
	}
	for _, typ := range ClientCommandTypes {
		if !seen[typ] {
			t.Errorf("%s never ran; widen the generator", typ)
		}
	}
	if !differed {
		t.Error("no command ever needed the participant; the test is vacuous")
	}
	for _, c := range []struct {
		cmd  Command
		want bool
	}{
		{AddLot{Name: "a"}, false}, {AddLot{Name: "a", Amount: 1}, true}, {AddCost{}, true}, {SetLotAmount{}, true},
		{ReplaceLots{Lots: []SavedLot{{Name: "a"}}}, false},
		{ReplaceLots{Lots: []SavedLot{{Name: "a"}, {Name: "b", Amount: 2}}}, true},
		{AddPendingBid{}, false}, {Undo{}, false}, {ClearLots{}, false},
	} {
		if got := NeedsActorParticipant(c.cmd); got != c.want {
			t.Errorf("NeedsActorParticipant(%#v) = %v, want %v", c.cmd, got, c.want)
		}
	}
}
