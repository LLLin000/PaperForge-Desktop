package fuzzy

import "testing"

func TestScoreTextPrefersExactPrefixAndBoundaries(t *testing.T) {
	exact, ok := ScoreText("smith2025gel", "smith2025gel")
	if !ok {
		t.Fatal("expected exact match")
	}
	prefix, ok := ScoreText("smith2025gel_biofilm", "smith2025gel")
	if !ok {
		t.Fatal("expected prefix match")
	}
	subseq, ok := ScoreText("s-m-i-t-h 2025 hydrogel", "smith2025gel")
	if !ok {
		t.Fatal("expected subsequence match")
	}
	if !(exact > prefix && prefix > subseq) {
		t.Fatalf("expected exact (%d) > prefix (%d) > subseq (%d)", exact, prefix, subseq)
	}
}

func TestMatchFieldsSupportsMultiTermCJKAndFoldHook(t *testing.T) {
	type paper struct {
		key     string
		title   string
		journal string
	}
	papers := []paper{
		{key: "zhang2025", title: "软骨再生水凝胶支架", journal: "Biomaterials"},
		{key: "smith2025", title: "pH-responsive HydroGel against MRSA Biofilm", journal: "Nature Materials"},
		{key: "chen2024", title: "CRISPR base editing in mice", journal: "Cell"},
	}

	pinyinHook := func(raw string) string {
		if raw == "软骨再生水凝胶支架" {
			return "ruanguzaishengshuiningjiaozhijia rgzssnjzj"
		}
		return ""
	}

	ranked := Rank(papers, "rgzs bio", func(p paper) ([]string, []int) {
		return []string{p.key, p.title, p.journal}, []int{3, 2, 1}
	}, pinyinHook, 5)

	if len(ranked) != 1 || ranked[0].Item.key != "zhang2025" {
		t.Fatalf("expected zhang2025 via pinyin hook + journal, got %+v", ranked)
	}

	ranked2 := Rank(papers, "ph-responsive mrsa", func(p paper) ([]string, []int) {
		return []string{p.key, p.title, p.journal}, []int{3, 2, 1}
	}, nil, 5)
	if len(ranked2) != 1 || ranked2[0].Item.key != "smith2025" {
		t.Fatalf("expected smith2025, got %+v", ranked2)
	}
}
