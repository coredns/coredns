package proxy

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"

	"github.com/miekg/dns"
)

const headerSize = 12

var (
	errCaseChanged   = errors.New("proxy: upstream changed the case of the query name")
	errOtherQuestion = errors.New("proxy: response to another question")
)

// question0x20 is the question of a query with a random case of the name (DNS 0x20). An off-path
// attacker who wants to spoof a response has to guess the case of every letter, besides the ID and the
// source port. Connections to an upstream are reused, so the source port isn't new for every query.
//
// See https://datatracker.ietf.org/doc/html/draft-vixie-dnsext-dns0x20-00.
type question0x20 struct {
	id   uint16
	orig []byte // The question section as it was in the request.
	sent []byte // The same with the random case.
}

// randomizeCase randomizes the case of the query name in the packed message m. It returns nil if there
// is no question.
func randomizeCase(m []byte) *question0x20 {
	if len(m) < headerSize || binary.BigEndian.Uint16(m[4:]) != 1 {
		return nil
	}

	var random [256 / 8]byte
	rand.Read(random[:]) // Never returns an error.

	off := headerSize
	for {
		if off >= len(m) || m[off] > 63 {
			return nil
		}
		label := int(m[off])
		off++
		if label == 0 {
			break
		}
		off += label
	}
	end := off + 4 // Type and class.
	if end > len(m) {
		return nil
	}

	q := &question0x20{id: binary.BigEndian.Uint16(m), orig: bytes.Clone(m[headerSize:end])}
	name := m[headerSize:off]
	for i := 0; i < len(name); {
		label := name[i+1 : i+1+int(name[i])]
		for j, c := range label {
			if bit := i + 1 + j; isLetter(c) && random[bit/8]&(1<<(bit%8)) != 0 {
				label[j] = c ^ 0x20
			}
		}
		i += 1 + len(label)
	}
	q.sent = bytes.Clone(m[headerSize:end])
	return q
}

// readMsg reads a response like dns.Conn.ReadMsg. The name in the question, the owner names that are a copy
// of it, and all names that are compressed with a pointer to it get their original case back.
//
// It returns errOtherQuestion if the response has another question, and errCaseChanged together with the
// response if only the case of the name differs.
func (q *question0x20) readMsg(c *dns.Conn) (*dns.Msg, error) {
	m, err := c.ReadMsgHeader(nil)
	if err != nil {
		return nil, err
	}

	var (
		errCase error
		restore bool
	)
	if len(m) >= headerSize && binary.BigEndian.Uint16(m) == q.id && binary.BigEndian.Uint16(m[4:]) != 0 {
		end := headerSize + len(q.sent)
		if len(m) < end {
			return nil, errOtherQuestion
		}
		question := m[headerSize:end]
		if !bytes.Equal(question, q.sent) {
			if !equalFold(question, q.sent) {
				return nil, errOtherQuestion
			}
			errCase = errCaseChanged
		}
		copy(question, q.orig)
		restore = true
	}

	ret := new(dns.Msg)
	if err := ret.Unpack(m); err != nil {
		return ret, err
	}
	if restore {
		q.restoreOwners(ret)
	}
	return ret, errCase
}

// restoreOwners restores the name of the records that have a copy of the query name instead of a pointer to
// the question.
func (q *question0x20) restoreOwners(m *dns.Msg) {
	sent, _, err := dns.UnpackDomainName(q.sent, 0)
	if err != nil || len(m.Question) == 0 {
		return
	}
	for _, section := range [][]dns.RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range section {
			if rr.Header().Name == sent {
				rr.Header().Name = m.Question[0].Name
			}
		}
	}
}

// equalFold returns whether two questions of the same length differ only in the case of the name.
func equalFold(a, b []byte) bool {
	for i := range a {
		if a[i] != b[i] && (a[i]^b[i] != 0x20 || !isLetter(a[i])) {
			return false
		}
	}
	return true
}

func isLetter(c byte) bool {
	c |= 0x20
	return 'a' <= c && c <= 'z'
}
