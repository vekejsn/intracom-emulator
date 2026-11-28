package emu

import "testing"

// A phone that has never had a dial plan downloaded classifies numbers with the
// table built into the ROM. Those are the answers the
// reverse-engineering notes decode from it, including the reason a free 0800
// needs a plan of its own: the built-in table settles 0800 at "08", paid category 1.
func TestFactoryPhoneUsesTheBuiltInTable(t *testing.T) {
	rom, cfg := load(t)
	cases := []struct {
		number string
		want   string
		after  string // the digits typed when the classifier settled
	}{
		{"0800123456", "paid 1", "08"},
		{"0712345", "paid 1", "07"},
		{"911", "free", "911"},
		{"971234", "barred", "971"},
	}
	for _, c := range cases {
		p, err := NewCustomerPhone(rom, cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		answers, err := p.Dial(c.number)
		if err != nil {
			t.Fatalf("%s: %v", c.number, err)
		}
		if len(answers) == 0 {
			t.Fatalf("%s: the classifier gave no answer", c.number)
		}
		var settled *Classification
		for i := range answers {
			if answers[i].Name() != "undecided" {
				settled = &answers[i]
				break
			}
		}
		if settled == nil || settled.Name() != c.want || settled.Digits != c.after {
			t.Errorf("%s: classified as %+v (all answers %v), want %q after %q", c.number, settled, answers, c.want, c.after)
		}
	}
}

func TestCategoryNames(t *testing.T) {
	for code, want := range map[int]string{0x20: "free", 0x10: "barred", 0: "paid 0", 9: "paid 9", 0xFF: "undecided", 0xAA: "no route"} {
		if got := CategoryName(code); got != want {
			t.Errorf("%#x: %q, want %q", code, got, want)
		}
	}
}
