package glimmer

import "wememo/internal/textseg"

func wordFrequenciesWithAnalyzer(an *textseg.Analyzer, messages []string) []WordCount {
	freqs := an.WordFrequencies(messages)
	if len(freqs) > 200 {
		freqs = freqs[:200]
	}
	out := make([]WordCount, len(freqs))
	for i, wf := range freqs {
		out[i] = WordCount{Word: wf.Word, Count: wf.Count}
	}
	return out
}
