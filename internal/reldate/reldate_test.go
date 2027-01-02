package reldate

import (
	"testing"
	"time"
)

func TestAnnotate(t *testing.T) {
	wednesday := time.Date(2023, time.March, 29, 23, 30, 0, 0, time.UTC)
	cases := map[string]string{
		"I went yesterday.":               "I went yesterday (28 March 2023).",
		"Last night was fun":              "Last night (28 March 2023) was fun",
		"See you tomorrow":                "See you tomorrow (30 March 2023)",
		"last month we moved":             "last month (February 2023) we moved",
		"next year I retire":              "next year (2024) I retire",
		"we met last week":                "we met last week (the week before 29 March 2023)",
		"we met last Friday":              "we met last Friday (24 March 2023)",
		"last Wednesday":                  "last Wednesday (22 March 2023)",
		"next Wednesday":                  "next Wednesday (5 April 2023)",
		"three years ago and 2 days ago":  "three years ago (around 2020) and 2 days ago (27 March 2023)",
		"a month ago":                     "a month ago (around February 2023)",
		"today's world, yesterday’s news": "today's world, yesterday’s news",
		"I lasted weeks":                  "I lasted weeks",
		"yesterday (28 March 2023)":       "yesterday (28 March 2023)",
		"पिछला yesterday":                 "पिछला yesterday (28 March 2023)",
		"":                                "",
	}
	for text, want := range cases {
		if got := Annotate(text, wednesday); got != want {
			t.Errorf("Annotate(%q) got %q want %q", text, got, want)
		}
	}
}

func TestAnnotateUsesTheSpeakersOwnDay(t *testing.T) {
	kolkata := time.FixedZone("IST", 5*3600+1800)
	said := time.Date(2023, time.May, 8, 1, 0, 0, 0, kolkata)
	if got := Annotate("yesterday", said); got != "yesterday (7 May 2023)" {
		t.Fatalf("got %q", got)
	}
}

func TestAnnotateTwiceChangesNothing(t *testing.T) {
	said := time.Date(2024, time.January, 31, 0, 0, 0, 0, time.UTC)
	once := Annotate("last month, next month and two weeks ago", said)
	if again := Annotate(once, said); again != once {
		t.Fatalf("got %q want %q", again, once)
	}
}

func BenchmarkAnnotate(b *testing.B) {
	said := time.Date(2023, time.May, 8, 0, 0, 0, 0, time.UTC)
	for b.Loop() {
		Annotate("Caroline: I went to a support group yesterday and it was so powerful, I might go again next month.", said)
	}
}
