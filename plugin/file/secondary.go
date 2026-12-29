package file

import (
	"math/rand"
	"time"

	"github.com/coredns/coredns/plugin/transfer"

	"github.com/miekg/dns"
)

// TransferInFunc transfers zone data into z.
type TransferInFunc func(z *Zone, t *transfer.Transfer) error

// TransferIn retrieves the zone from the masters, parses it and sets it live.
func (z *Zone) TransferIn(t *transfer.Transfer) error {
	return z.TransferInWithRecords(t, nil)
}

// TransferInWithRecords retrieves the zone from the masters, calls validate
// with the transferred records, and sets the zone live if validation succeeds.
func (z *Zone) TransferInWithRecords(t *transfer.Transfer, validate func([]dns.RR) error) error {
	if len(z.TransferFrom) == 0 {
		return nil
	}
	m := new(dns.Msg)
	m.SetAxfr(z.origin)

	var (
		Err error
		tr  string
		z1  *Zone
	)
	var transferred []dns.RR

Transfer:
	for _, tr = range z.TransferFrom {
		t := new(dns.Transfer)
		c, err := t.In(m, tr)
		if err != nil {
			log.Errorf("Failed to setup transfer `%s' with `%q': %v", z.origin, tr, err)
			Err = err
			continue Transfer
		}
		candidate := z.CopyWithoutApex()
		var records []dns.RR
		for env := range c {
			if env.Error != nil {
				log.Errorf("Failed to transfer `%s' from %q: %v", z.origin, tr, env.Error)
				Err = env.Error
				continue Transfer
			}
			for _, rr := range env.RR {
				if err := candidate.Insert(rr); err != nil {
					log.Errorf("Failed to parse transfer `%s' from: %q: %v", z.origin, tr, err)
					Err = err
					continue Transfer
				}
				if validate != nil {
					records = append(records, rr)
				}
			}
		}
		z1 = candidate
		transferred = records
		Err = nil
		break
	}
	if Err != nil {
		return Err
	}
	if validate != nil {
		if err := validate(transferred); err != nil {
			return err
		}
	}

	z.setData(z1.Apex, z1.Tree)
	log.Infof("Transferred: %s from %s", z.origin, tr)

	// Send notify messages to secondary servers
	if t != nil {
		if err := t.Notify(z.origin); err != nil {
			log.Warningf("Failed sending notifies: %s", err)
		}
	}
	return nil
}

// shouldTransfer checks the primaries of zone, retrieves the SOA record, checks the current serial
// and the remote serial and will return true if the remote one is higher than the locally configured one.
// A zone that has no data yet, or whose data has expired, is transferred whatever the remote serial is.
func (z *Zone) shouldTransfer() (bool, error) {
	c := new(dns.Client)
	c.Net = "tcp" // do this query over TCP to minimize spoofing
	m := new(dns.Msg)
	m.SetQuestion(z.origin, dns.TypeSOA)

	var Err error
	serial := -1

Transfer:
	for _, tr := range z.TransferFrom {
		Err = nil
		ret, _, err := c.Exchange(m, tr)
		if err != nil || ret.Rcode != dns.RcodeSuccess {
			Err = err
			continue
		}
		for _, a := range ret.Answer {
			if a.Header().Rrtype == dns.TypeSOA {
				serial = int(a.(*dns.SOA).Serial)
				break Transfer
			}
		}
	}
	if serial == -1 {
		return false, Err
	}
	z.RLock()
	soa, expired := z.SOA, z.Expired
	z.RUnlock()
	if soa == nil || expired {
		return true, Err
	}
	return less(soa.Serial, uint32(serial)), Err // #nosec G115 -- serial fits in uint32 per DNS RFC
}

// less returns true of a is smaller than b when taking RFC 1982 serial arithmetic into account.
func less(a, b uint32) bool {
	if a < b {
		return (b - a) <= MaxSerialIncrement
	}
	return (a - b) > MaxSerialIncrement
}

// Update updates the secondary zone according to its SOA. It will run for the life time of the server
// and uses the SOA parameters. Every refresh it will check for a new SOA number. If that fails (for all
// server) it will retry every retry interval. If the zone failed to transfer before the expire, the zone
// will be marked expired.
func (z *Zone) Update(updateShutdown chan bool, t *transfer.Transfer) error {
	return z.UpdateWithTransfer(updateShutdown, t, (*Zone).TransferIn)
}

// UpdateWithTransfer updates the secondary zone using transferIn for zone transfers.
func (z *Zone) UpdateWithTransfer(updateShutdown chan bool, t *transfer.Transfer, transferIn TransferInFunc) error {
	// If we don't have a SOA, we don't have a zone, wait for it to appear.
	for z.getSOA() == nil {
		if waitOrShutdown(updateShutdown, time.Second) {
			return nil
		}
	}
	retryActive := false

Restart:
	if updateStopped(updateShutdown) {
		return nil
	}
	soa := z.getSOA()
	refresh := time.Second * time.Duration(max(soa.Refresh, 1))
	retry := time.Second * time.Duration(max(soa.Retry, 1))
	expire := time.Second * time.Duration(max(soa.Expire, 1))

	refreshTicker := time.NewTicker(refresh)
	retryTicker := time.NewTicker(retry)
	expireTicker := time.NewTicker(expire)

	for {
		select {
		case <-expireTicker.C:
			if !retryActive {
				break
			}
			z.Lock()
			z.Expired = true
			z.Unlock()

		case <-retryTicker.C:
			if !retryActive {
				break
			}

			if waitOrShutdown(updateShutdown, jitter(2000)) { // 2s randomize
				stopUpdateTickers(refreshTicker, retryTicker, expireTicker)
				return nil
			}

			ok, err := z.shouldTransfer()
			if err != nil {
				log.Warningf("Failed retry check %s", err)
				continue
			}

			if ok {
				if err := transferIn(z, t); err != nil {
					// transfer failed, leave retryActive true
					break
				}
			}

			// no errors, stop timers and restart
			retryActive = false
			stopUpdateTickers(refreshTicker, retryTicker, expireTicker)
			goto Restart

		case <-refreshTicker.C:

			if waitOrShutdown(updateShutdown, jitter(5000)) { // 5s randomize
				stopUpdateTickers(refreshTicker, retryTicker, expireTicker)
				return nil
			}

			ok, err := z.shouldTransfer()
			if err != nil {
				log.Warningf("Failed refresh check %s", err)
				retryActive = true
				continue
			}

			if ok {
				if err := transferIn(z, t); err != nil {
					// transfer failed
					retryActive = true
					break
				}
			}

			// no errors, stop timers and restart
			retryActive = false
			stopUpdateTickers(refreshTicker, retryTicker, expireTicker)
			goto Restart

		case <-updateShutdown:
			stopUpdateTickers(refreshTicker, retryTicker, expireTicker)
			return nil
		}
	}
}

func waitOrShutdown(updateShutdown <-chan bool, d time.Duration) bool {
	if updateStopped(updateShutdown) {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return false
	case <-updateShutdown:
		return true
	}
}

func updateStopped(updateShutdown <-chan bool) bool {
	select {
	case <-updateShutdown:
		return true
	default:
		return false
	}
}

func stopUpdateTickers(tickers ...*time.Ticker) {
	for _, ticker := range tickers {
		ticker.Stop()
	}
}

// jitter returns a random duration between [0,n) * time.Millisecond
func jitter(n int) time.Duration {
	r := rand.Intn(n) // #nosec G404 -- non-cryptographic jitter to spread transfer attempts.
	return time.Duration(r) * time.Millisecond
}

// MaxSerialIncrement is the maximum difference between two serial numbers. If the difference between
// two serials is greater than this number, the smaller one is considered greater.
const MaxSerialIncrement uint32 = 2147483647
