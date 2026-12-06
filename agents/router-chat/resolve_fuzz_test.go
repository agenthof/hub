package main

import "testing"

// FuzzResolve feeds arbitrary model replies to resolve. It must never panic,
// and on success the index must name an existing menu entry.
func FuzzResolve(f *testing.F) {
	f.Add("2", 3)
	f.Add("", 3)
	f.Add("  \"2\".  \n", 3)
	f.Add("The answer is 2", 3)
	f.Add("7", 3)
	f.Add("0", 3)
	f.Add("abc", 3)
	f.Add("99999999999999999999999999", 3)
	f.Add("\u0662", 3)
	f.Add("1\x00", 1)

	f.Fuzz(func(t *testing.T, reply string, n int) {
		// Clamp n into 1..1000 so a menu always has at least one entry.
		n %= 1000
		if n < 0 {
			n = -n
		}
		n++

		idx, ok := resolve(reply, n)
		if !ok {
			if idx != 0 {
				t.Fatalf("resolve(%q, %d) = %d, false; want index 0 on no match", reply, n, idx)
			}
			return
		}
		if idx < 0 || idx >= n {
			t.Fatalf("resolve(%q, %d) = %d, true; index out of range", reply, n, idx)
		}
	})
}
