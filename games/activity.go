package games

import (
	"fmt"
	"io"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Activity is book-authored text. ID selects an ordinary Go checker and example
// in the launcher; it is not a Go type name or a DISSY protocol ID.
type Activity struct {
	// Catalogue name connecting this activity to its Go example and checker.
	ID string `yaml:"id"`
	// Course topic that groups the activity on the learning page.
	Topic string `yaml:"topic"`
	// Student-facing text shown by Game.Explanation.
	Instruction string `yaml:"explanation"`
}

// LoadActivity reads one book-authored activity and validates the fields the
// launcher needs to connect its instructions to an example.
func LoadActivity(path string) (Activity, error) {
	file, err := os.Open(path)
	if err != nil {
		return Activity{}, err
	}
	defer file.Close()
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	var activity Activity
	if err := decoder.Decode(&activity); err != nil {
		return Activity{}, fmt.Errorf("read activity: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Activity{}, fmt.Errorf("activity must contain exactly one YAML document")
	}
	if strings.TrimSpace(activity.ID) == "" || strings.TrimSpace(activity.Topic) == "" || strings.TrimSpace(activity.Instruction) == "" {
		return Activity{}, fmt.Errorf("activity needs id, topic, and explanation")
	}
	return activity, nil
}

// WithCheck attaches executable behaviour without putting it in the book data.
func (activity Activity) WithCheck(check Check) Game {
	if check == nil {
		panic(fmt.Errorf("activity %q needs a check", activity.ID))
	}
	return describedGame{activity, check}
}

// WithProgress attaches a check and optional-interface progress observations.
func (activity Activity) WithProgress(check Check, progress func(View) []Milestone) Game {
	if check == nil {
		panic(fmt.Errorf("activity %q needs a check", activity.ID))
	}
	if progress == nil {
		panic(fmt.Errorf("activity %q needs a progress function", activity.ID))
	}
	return describedProgressGame{describedGame{activity, check}, progress}
}

// describedGame pairs the displayed instructions with the Go check that
// inspects the run.
type describedGame struct {
	activity Activity
	check    Check
}

// Explanation returns the instructions supplied by the activity author.
func (game describedGame) Explanation() string              { return game.activity.Instruction }
// DidIWin evaluates the attached check at the current observation boundary.
func (game describedGame) DidIWin(view View) (bool, string) { return game.check(view) }

// describedProgressGame adds per-milestone feedback to an activity with an
// overall completion check.
type describedProgressGame struct {
	describedGame
	progress func(View) []Milestone
}

// Progress evaluates the attached milestone check against the same view as
// DidIWin.
func (game describedProgressGame) Progress(view View) []Milestone { return game.progress(view) }
