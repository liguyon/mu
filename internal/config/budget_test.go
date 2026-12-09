package config

import "testing"

func TestBudgetTiers(t *testing.T) {
	t.Parallel()

	type budget struct {
		wq, reserve, prompt, head, result, input, trigger, target, tail int
	}
	cases := []struct {
		name    string
		window  int
		ceiling int
		want    budget
	}{
		{"16k", 16_384, 32_768, budget{16_384, 2_048, 14_336, 2_457, 1_024, 2_048, 11_059, 6_963, 4_096}},
		{"32k", 65_536, 32_768, budget{32_768, 4_096, 28_672, 4_915, 2_048, 4_096, 22_118, 13_926, 8_192}},
		{"64k", 65_536, 65_536, budget{65_536, 4_096, 61_440, 9_830, 4_096, 8_192, 48_332, 31_948, 16_384}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wq := Wq(tc.window, tc.ceiling, 0)
			got := budget{wq, R(wq), P(wq), HeadCap(wq), PerResultCap(wq), InputCap(wq), FoldTrigger(wq), FoldTarget(wq), Tail(wq)}
			if got != tc.want {
				t.Errorf("budget = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestReasoningBudget(t *testing.T) {
	t.Parallel()

	cfg := Defaults()
	if got := cfg.ReasoningBudget(32_768); got != 0 {
		t.Errorf("reasoning off: B = %d, want 0", got)
	}

	cfg.Reasoning = ReasoningBudget
	if got := cfg.ReasoningBudget(16_384); got != 2_048 {
		t.Errorf("default budget for 16k: B = %d, want 2048", got)
	}

	cfg.ReasoningCap = new(8_192)
	if got := cfg.ReasoningBudget(65_536); got != 4_096 {
		t.Errorf("raised cap: B = %d, want 4096", got)
	}

	cfg.ReasoningCap = new(1_024)
	if got := Wq(32_768, cfg.Ceiling, cfg.ReasoningBudget(32_768)); got != 31_744 {
		t.Errorf("working window with lower cap = %d, want 31744", got)
	}
}
