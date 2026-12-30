package spell

import "bytes"

// dictIndex finds a word's lines in the text of a `.dic` file. It chains
// lines by a hash of their word, so it holds two arrays and no strings.
type dictIndex struct {
	text  []byte
	heads []int32 // hash -> its first line, plus one
	next  []int32 // line -> the next with its hash, plus one
	start []int32 // line -> its offset in text
}

const dictBuckets = 1 << 16

func newDictIndex(text []byte) *dictIndex {
	d := &dictIndex{text: text, heads: make([]int32, dictBuckets)}
	d.start = make([]int32, 0, bytes.Count(text, []byte("\n"))+1)
	for at := 0; at < len(text); {
		d.start = append(d.start, int32(at))
		end := bytes.IndexByte(text[at:], '\n')
		if end < 0 {
			break
		}
		at += end + 1
	}
	d.next = make([]int32, len(d.start))
	for i := len(d.start) - 1; i >= 0; i-- { // backward, to chain in file order
		h := dictHash(text[d.start[i]:])
		d.next[i], d.heads[h] = d.heads[h], int32(i+1) //nolint:gosec // a dictionary is a few megabytes
	}
	return d
}

// lines calls fn with each line that may hold word, in file order.
func (d *dictIndex) lines(word string, fn func(line []byte)) {
	for i := d.heads[dictHash([]byte(word))]; i > 0; i = d.next[i-1] {
		line, _, _ := bytes.Cut(d.text[d.start[i-1]:], []byte("\n"))
		fn(line)
	}
}

// dictHash hashes the start of s (FNV-1a), up to what may end a word in a
// dictionary line. An escaped slash ends it too, so `and\/or` and "and/or"
// hash alike.
func dictHash(s []byte) uint32 {
	h := uint32(2166136261)
	for _, c := range s {
		switch c {
		case '/', '\\', ' ', '\t', '\r', '\n':
			return (h ^ h>>16) % dictBuckets
		}
		h = (h ^ uint32(c)) * 16777619
	}
	return (h ^ h>>16) % dictBuckets
}
