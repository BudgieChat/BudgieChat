package markdown

import (
	"container/list"
	"encoding/json"
	"sync"
	"time"
)

// Cache keeps rendered trees in memory, least recently used out first.
// Trees are not stored in the db; they are made again when a message is read.
type Cache struct {
	mu    sync.Mutex
	ll    *list.List
	items map[cacheKey]*list.Element
	size  int
}

// an edit changes edited_at, so an edited message gets a new key
type cacheKey struct {
	id     int64
	edited int64
}

type entry struct {
	key cacheKey
	val json.RawMessage
}

func NewCache() *Cache {
	return &Cache{ll: list.New(), items: map[cacheKey]*list.Element{}}
}

// Render returns the JSON tree of a message. maxBytes is the cache size limit.
func (c *Cache) Render(id int64, editedAt *time.Time, body string, maxBytes int) json.RawMessage {
	k := cacheKey{id: id}
	if editedAt != nil {
		k.edited = editedAt.UnixNano()
	}
	c.mu.Lock()
	if e, ok := c.items[k]; ok {
		c.ll.MoveToFront(e)
		v := e.Value.(*entry).val
		c.mu.Unlock()
		return v
	}
	c.mu.Unlock()

	v, _ := json.Marshal(Parse(body))

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[k]; !ok {
		c.items[k] = c.ll.PushFront(&entry{k, v})
		c.size += len(v)
	}
	for c.size > maxBytes && c.ll.Len() > 0 {
		e := c.ll.Remove(c.ll.Back()).(*entry)
		delete(c.items, e.key)
		c.size -= len(e.val)
	}
	return v
}
