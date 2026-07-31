package assistant

import "strings"

// Small models answer in markdown whatever the prompt asks for, and a shop
// screen showing literal ** and * looks broken.
//
// The obvious fix — render the markdown to HTML — would mean marking model
// output as trusted HTML, which is exactly the thing not to do with generated
// text. So the answer is split into typed blocks here and the template renders
// real elements around each one, with every string still escaped individually.
// The model gets to influence structure, never markup.

// BlockKind is how a line of an answer should be shown.
type BlockKind string

const (
	BlockParagraph BlockKind = "p"
	BlockBullet    BlockKind = "li"
)

// Block is one renderable piece of an answer.
type Block struct {
	Kind BlockKind
	Text string
}

// Format turns generated text into blocks.
func Format(answer string) []Block {
	var out []Block
	for _, raw := range strings.Split(answer, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		kind := BlockParagraph
		if bullet, ok := trimBullet(line); ok {
			kind, line = BlockBullet, bullet
		}
		line = stripEmphasis(line)
		if line == "" {
			continue
		}
		out = append(out, Block{Kind: kind, Text: line})
	}
	if len(out) == 0 && strings.TrimSpace(answer) != "" {
		out = append(out, Block{Kind: BlockParagraph, Text: strings.TrimSpace(answer)})
	}
	return out
}

// trimBullet removes a leading list marker, if there is one.
func trimBullet(line string) (string, bool) {
	for _, marker := range []string{"* ", "- ", "• ", "*   ", "+ "} {
		if strings.HasPrefix(line, marker) {
			return strings.TrimSpace(line[len(marker):]), true
		}
	}
	return line, false
}

// stripEmphasis drops markdown emphasis runs.
//
// Only the markers go; the words between them stay. Dropping the content would
// lose a product name, which is the opposite of helpful.
func stripEmphasis(s string) string {
	for _, marker := range []string{"***", "**", "__", "*", "_", "`"} {
		if strings.Count(s, marker) >= 2 {
			s = strings.ReplaceAll(s, marker, "")
		}
	}
	// A heading marker at the start is structure we already express as a block.
	s = strings.TrimLeft(s, "#")
	return strings.TrimSpace(s)
}
