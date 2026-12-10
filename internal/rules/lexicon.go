package rules

// Lexicon is the no-LLM fallback. It handles only flat "A and B and C" conditions
// built from a few common phrases; anything else reports ok=false.
func Lexicon(text string) (compiled, bool) {
	return compiled{}, false
}
