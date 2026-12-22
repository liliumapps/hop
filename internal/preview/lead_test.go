package preview

import "testing"

func TestLead(t *testing.T) {
	for in, want := range map[string]string{
		"# hop\n\n[![ci](a.svg)](b)\n![shot](x.png)\n\nJump **between** [repos](http://x)\nand `files`.\n\nMore.": "Jump between repos and files.",
		"Title\n=====\n\n```sh\nmake\n```\n\n- a list\n\nThe text.":                                               "The text.",
		"<p align=\"center\"><img src=\"a\"></p>\n\n<b>Fast</b> tool":                                             "Fast tool",
		"---\ntitle: x\n---\nHello": "Hello",
		"# only a title":            "",
		"":                          "",
	} {
		if got := Lead(in); got != want {
			t.Errorf("Lead(%q) = %q, want %q", in, got, want)
		}
	}
}
