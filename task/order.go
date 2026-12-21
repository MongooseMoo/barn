package task

import (
	"math"
	"math/rand/v2"
	"sync/atomic"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// Order names the tasks that run one after another, in the order they became
// ready: those one slice readied together, and those one connection's commands
// left behind. Tasks of different orders do not wait for each other. Toast runs
// every task of a programmer one after another (tasks.cc run_ready_tasks), so
// it keeps these orders too. The zero Order is that of a task nothing else is
// ordered with.
type Order uint64

var (
	orderSeed = rand.Uint64()
	newOrders atomic.Uint64
)

// mix is the finalizer of splitmix64, a bijection.
func mix(x uint64) uint64 {
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return x ^ x>>31
}

func orderOf(x uint64) Order { return Order(max(1, mix(orderSeed^x))) }

// ConnectionOrder is the order of what player's commands leave behind.
func ConnectionOrder(player types.ObjID) Order { return orderOf(uint64(player)<<1 | 1) }

// After is the order of a task that waits for seconds. Tasks of one order that
// wait equally long become ready together. Loops that wait differently
// have nothing to keep in order, and one must not hold up another.
func (o Order) After(seconds float64) Order {
	if o == 0 || !(seconds > 0) {
		return o
	}
	return orderOf(mix(uint64(o)) + math.Float64bits(seconds))
}

// SetOrder places a task that has not been published yet.
func (t *State) SetOrder(o Order) { t.order = o }

// Order returns the order of the slice t is ready for.
func (t *State) Order() Order {
	t.Mu.RLock()
	defer t.Mu.RUnlock()
	return t.order
}

// Readied returns the order of the tasks t's current slice readies, and when
// that slice began. The task joins them if it had no order.
func (t *State) Readied() (Order, time.Time) {
	t.Mu.Lock()
	defer t.Mu.Unlock()
	if t.sliceOrder == 0 {
		t.sliceOrder = NewOrder()
		if t.order == 0 {
			t.order = t.sliceOrder
		}
	}
	return t.sliceOrder, t.sliceStart
}

// NewOrder returns an order no other task has.
func NewOrder() Order { return orderOf(newOrders.Add(1) << 1) }
