package store

import (
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/Voyrox/Parallax/src/core"
)

func BenchmarkCommit(b *testing.B) {
	for _, size := range []int{1024, 64 << 10, 1 << 20} {
		b.Run(fmt.Sprintf("%dKiB", size>>10), func(b *testing.B) {
			s, err := Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			if _, err = s.Deploy(core.Module{Name: "batch", Code: []byte("test")}); err != nil {
				b.Fatal(err)
			}
			if err = s.Register("a"); err != nil {
				b.Fatal(err)
			}
			j, err := s.Submit(core.SubmitRequest{Module: "batch", Node: "a"})
			if err != nil {
				b.Fatal(err)
			}
			state := make([]byte, size)
			b.SetBytes(int64(size))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if i%1000 == 0 {
					if err = s.Register("a"); err != nil {
						b.Fatal(err)
					}
				}
				binary.LittleEndian.PutUint64(state, uint64(i))
				j, err = s.Commit(j.ID, core.CommitRequest{Node: "a", Generation: 1, Sequence: j.Sequence, State: state})
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
