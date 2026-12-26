package actweight_test

import (
	"testing"

	"newton/internal/actweight"
	"newton/internal/store"
)

// addLight and addHeavy add a measure of real weight 0 and 5 for loadShare.
func addLight(b *actweight.Book, cmd string) {
	m := measure(100, 0.001, 0.1)
	m.Command = cmd
	b.AddMeasure(m, "/w/9", loadShare)
}

func addHeavy(b *actweight.Book, cmd string) {
	m := measure(10_000, 0.9, 0.1)
	m.Command = cmd
	b.AddMeasure(m, "/w/9", loadShare)
}

// A command never seen takes the weight of its heaviest piece.
func TestBookTakesTheHeaviestPiece(t *testing.T) {
	b := actweight.NewBook()
	addLight(b, "gofmt -l .")
	addHeavy(b, "go test ./...")
	check(t, b, "gofmt -l internal && go test ./... -v", 5, actweight.OriginEstimated)
	check(t, b, "go test ./... -v; gofmt -l internal", 5, actweight.OriginEstimated)
}

// Pieces never weighed do not change the weight, and a command made of them only keeps 0.
func TestBookIgnoresUnweighedPieces(t *testing.T) {
	b := actweight.NewBook()
	addHeavy(b, "cd x && go test ./... | tail && echo ok")
	check(t, b, "ls -l\necho ok\ngo test -v ./... | grep FAIL", 5, actweight.OriginEstimated)
	check(t, b, "ls && echo ok", 0, actweight.OriginNone)
	check(t, b, "A=1; B=2", 0, actweight.OriginNone)
}

func TestBookEstimatesZero(t *testing.T) {
	b := actweight.NewBook()
	addLight(b, "go vet ./a")
	check(t, b, "go vet ./b", 0, actweight.OriginEstimated)
}

// The measure of a heavy command goes to one piece only: a piece known as light stays light.
func TestBookHeavyCommandSparesItsLightPiece(t *testing.T) {
	b := actweight.NewBook()
	addLight(b, "make fmt")
	addHeavy(b, "make fmt && make test")
	check(t, b, "make fmt -v", 0, actweight.OriginEstimated)
	check(t, b, "make test -v", 5, actweight.OriginEstimated)
}

// A light command gives 0 to all its pieces.
func TestBookLightCommandMarksEveryPiece(t *testing.T) {
	b := actweight.NewBook()
	addLight(b, "make fmt && gofmt -l .")
	check(t, b, "make fmt -v", 0, actweight.OriginEstimated)
	check(t, b, "gofmt -d .", 0, actweight.OriginEstimated)
}

func TestBookMeasuredCommandIsLearned(t *testing.T) {
	b := actweight.NewBook()
	for range 3 {
		m := measure(10_000, 0.15, 0.1)
		m.Command = "go build && go vet"
		b.AddMeasure(m, "/w/9", loadShare)
		addHeavy(b, "go build ./x")
	}
	check(t, b, "go build && go vet", 2, actweight.OriginLearned)
}

func TestBookWithoutResemblanceStarts(t *testing.T) {
	b := actweight.NewBook()
	check(t, b, "go test ./...", actweight.StartWeight, actweight.OriginStart)
	// A measure of unknown RAM or CPU is ignored.
	for _, m := range []store.CommandMeasure{{Command: "go test ./a", DurationMS: 10, CPUMS: new(int64)},
		{Command: "go test ./a", DurationMS: 10, PeakBytes: new(int64)}} {
		b.AddMeasure(m, "/w/9", loadShare)
	}
	check(t, b, "go test ./...", actweight.StartWeight, actweight.OriginStart)
	check(t, b, "go test ./a", actweight.StartWeight, actweight.OriginStart)
	addHeavy(b, "make test")
	check(t, b, "go test ./... && npm ci", actweight.StartWeight, actweight.OriginStart)
}

// A piece never measured is supposed as heavy as what it looks like: the measure goes to a measured piece supposed
// heavier, wherever it is in the command.
func TestBookNeverMeasuredPieceTakesTheHeavyMeasure(t *testing.T) {
	b := actweight.NewBook()
	addLight(b, "make fmt")
	m := measure(10_000, 0.05, 0.1) // band 1
	m.Command = "go vet"
	b.AddMeasure(m, "/w/9", loadShare)
	addHeavy(b, "go vet && make check")
	// « go vet » is supposed at 1, « make check » at 0, as « make fmt »: the measure goes to « go vet ».
	check(t, b, "make check -v", 0, actweight.OriginEstimated)
	check(t, b, "go vet -x", 5, actweight.OriginEstimated)
}

// A heavy command run again and again does not make heavy its light piece, which has its own measures.
func TestBookRepeatedHeavyCommandSparesItsLightPiece(t *testing.T) {
	for _, times := range []int{3, 10} {
		b := actweight.NewBook()
		addLight(b, "make fmt && gofmt -l .")
		for range times {
			addHeavy(b, "make fmt && make test")
		}
		check(t, b, "make fmt", 0, actweight.OriginEstimated)
		check(t, b, "make test && gofmt -d .", 5, actweight.OriginEstimated)
	}
}
