package service

import "sync"

var paymentOrderLocks sync.Map
var paymentOrderLockCreate sync.Mutex

type refCountedPaymentOrderMutex struct {
	mu       sync.Mutex
	refCount int
}

// LockPaymentOrder serializes provider callbacks and authoritative order
// queries in one process. Database row locks and unique accounting keys remain
// the cross-process source of truth.
func LockPaymentOrder(tradeNo string) {
	paymentOrderLockCreate.Lock()
	var lock *refCountedPaymentOrderMutex
	if value, ok := paymentOrderLocks.Load(tradeNo); ok {
		lock = value.(*refCountedPaymentOrderMutex)
	} else {
		lock = &refCountedPaymentOrderMutex{}
		paymentOrderLocks.Store(tradeNo, lock)
	}
	lock.refCount++
	paymentOrderLockCreate.Unlock()
	lock.mu.Lock()
}

func UnlockPaymentOrder(tradeNo string) {
	value, ok := paymentOrderLocks.Load(tradeNo)
	if !ok {
		return
	}
	lock := value.(*refCountedPaymentOrderMutex)
	lock.mu.Unlock()

	paymentOrderLockCreate.Lock()
	lock.refCount--
	if lock.refCount == 0 {
		paymentOrderLocks.Delete(tradeNo)
	}
	paymentOrderLockCreate.Unlock()
}
