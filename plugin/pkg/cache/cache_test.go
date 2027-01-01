package cache

import (
	"math/rand/v2"
	"sync"
	"testing"
)

func TestCacheAddAndGet(t *testing.T) {
	const N = shardSize * 4
	c := New[int](N)
	c.Add(1, 1)

	if _, found := c.Get(1); !found {
		t.Fatal("Failed to find inserted record")
	}

	for i := range N {
		c.Add(uint64(i), 1)
	}
	for i := range N {
		c.Add(uint64(i), 1)
		if c.Len() != N {
			t.Fatal("A item was unnecessarily evicted from the cache")
		}
	}
}

func TestCacheLen(t *testing.T) {
	c := New[int](4)

	c.Add(1, 1)
	if l := c.Len(); l != 1 {
		t.Fatalf("Cache size should %d, got %d", 1, l)
	}

	c.Add(1, 1)
	if l := c.Len(); l != 1 {
		t.Fatalf("Cache size should %d, got %d", 1, l)
	}

	c.Add(2, 2)
	if l := c.Len(); l != 2 {
		t.Fatalf("Cache size should %d, got %d", 2, l)
	}
}

// checkLen checks that Len agrees with the number of elements in the shards.
func checkLen(t *testing.T, c *Cache[int]) {
	t.Helper()
	n := 0
	for _, s := range &c.shards {
		n += s.Len()
	}
	if l := c.Len(); l != n {
		t.Fatalf("Cache size should be %d, got %d", n, l)
	}
}

func TestCacheLenRemove(t *testing.T) {
	c := New[int](shardSize * 4)
	for i := range shardSize * 8 { // twice the capacity, so half is evicted
		c.Add(uint64(i), 1)
	}
	if l := c.Len(); l != shardSize*4 {
		t.Fatalf("Cache size should be %d, got %d", shardSize*4, l)
	}
	checkLen(t, c)

	c.Add(shardSize*8, 1) // make sure this key exists
	c.Remove(shardSize * 8)
	c.Remove(shardSize * 8) // no longer there, must not be counted twice
	if l := c.Len(); l != shardSize*4-1 {
		t.Fatalf("Cache size should be %d, got %d", shardSize*4-1, l)
	}
	checkLen(t, c)

	c.shards[1].Evict()
	if l := c.Len(); l != shardSize*4-2 {
		t.Fatalf("Cache size should be %d, got %d", shardSize*4-2, l)
	}
	checkLen(t, c)

	// The callback may delete from the map, also the same key more than once.
	c.Walk(func(items map[uint64]int, key uint64) bool {
		delete(items, key)
		delete(items, key)
		return true
	})
	if l := c.Len(); l != 0 {
		t.Fatalf("Cache size should be 0, got %d", l)
	}
	checkLen(t, c)
}

func TestCacheLenParallel(t *testing.T) {
	c := New[int](shardSize * 4)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i := range 5000 {
				k := rand.Uint64N(shardSize * 8)
				switch {
				case i%1000 == 0:
					c.Walk(func(items map[uint64]int, key uint64) bool {
						if key%3 == 0 {
							delete(items, key)
						}
						return true
					})
				case i%3 == 0:
					c.Remove(k)
				default:
					c.Add(k, 1)
				}
				if l := c.Len(); l < 0 || l > shardSize*4 {
					t.Errorf("Cache size should be between 0 and %d, got %d", shardSize*4, l)
					return
				}
			}
		})
	}
	wg.Wait()
	checkLen(t, c)
}

func TestCacheSharding(t *testing.T) {
	c := New[int](shardSize)
	for i := range shardSize * 2 {
		c.Add(uint64(i), 1)
	}
	for i, s := range c.shards {
		if s.Len() == 0 {
			t.Errorf("Failed to populate shard: %d", i)
		}
	}
}

func TestCacheWalk(t *testing.T) {
	c := New[int](10)
	exp := make([]int, 10*2)
	for i := range 10 * 2 {
		c.Add(uint64(i), 1)
		exp[i] = 1
	}
	got := make([]int, 10*2)
	c.Walk(func(items map[uint64]int, key uint64) bool {
		got[key] = items[key]
		return true
	})
	for i := range exp {
		if exp[i] != got[i] {
			t.Errorf("Expected %d, got %d", exp[i], got[i])
		}
	}
}

func BenchmarkCache(b *testing.B) {
	b.ReportAllocs()

	c := New[int](4)
	for b.Loop() {
		c.Add(1, 1)
		c.Get(1)
	}
}

func BenchmarkCacheLen(b *testing.B) {
	c := New[int](10000)
	for i := range 10000 {
		c.Add(uint64(i), 1)
	}
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			c.Len()
		}
	})
}
