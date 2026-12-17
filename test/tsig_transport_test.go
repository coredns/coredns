package test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/coredns/coredns/core/dnsserver"
	"github.com/coredns/coredns/pb"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// Verify the bytes actually sent to the client, after the tsig plugin and
// any final changes to the message by the server.
func TestTsigTransportResponse(t *testing.T) {
	for _, network := range []string{"https", "https3", "quic", "grpc"} {
		t.Run(network, func(t *testing.T) {
			conf := fmt.Sprintf(`%s://.:0 {
				bind 127.0.0.1
				tls ../plugin/tls/test_cert.pem ../plugin/tls/test_key.pem ../plugin/tls/test_ca.pem
				tsig {
					secret %s %s
				}
				hosts {
					192.0.2.1 test
				}
			}`, network, tsigKey, tsigSecret)
			s, udp, tcp, err := CoreDNSServerAndPorts(conf)
			require.NoError(t, err)
			defer s.Stop()

			t.Run("unsigned", func(t *testing.T) {
				m := new(dns.Msg).SetQuestion("test.", dns.TypeA)
				m.Id = 0
				query, err := m.Pack()
				require.NoError(t, err)
				resp := new(dns.Msg)
				require.NoError(t, resp.Unpack(exchangeTsig(t, network, udp, tcp, query)))
				require.Equal(t, dns.RcodeSuccess, resp.Rcode)
				require.Nil(t, resp.IsTsig())
			})

			for _, tc := range []struct {
				name, key, secret string
				age               time.Duration
				want              int
			}{
				{"valid", tsigKey, tsigSecret, 0, dns.RcodeSuccess},
				{"unknown key", "unknown.", tsigSecret, 0, dns.RcodeBadKey},
				{"bad MAC", tsigKey, "MTIzNA==", 0, dns.RcodeBadSig},
				{"expired", tsigKey, tsigSecret, 10 * time.Minute, dns.RcodeBadTime},
			} {
				t.Run(tc.name, func(t *testing.T) {
					const fudge = 120
					signed := time.Now().Add(-tc.age).Unix()
					m := new(dns.Msg).SetQuestion("test.", dns.TypeA)
					m.Id = 0 // Required for DoQ.
					m.SetEdns0(1232, true)
					m.SetTsig(tc.key, dns.HmacSHA256, fudge, signed)
					query, mac, err := dns.TsigGenerate(m, tc.secret, "", false)
					require.NoError(t, err)

					wire := exchangeTsig(t, network, udp, tcp, query)
					resp := new(dns.Msg)
					require.NoError(t, resp.Unpack(wire))
					sig := resp.IsTsig()
					require.NotNil(t, sig)
					require.Equal(t, tc.want, int(sig.Error))
					if tc.want == dns.RcodeSuccess {
						require.Equal(t, dns.RcodeSuccess, resp.Rcode)
						require.Len(t, resp.Answer, 1)
						require.NotNil(t, resp.IsEdns0())
						require.NoError(t, dns.TsigVerify(wire, tsigSecret, mac, false))
						return
					}

					require.Equal(t, dns.RcodeNotAuth, resp.Rcode)
					require.Empty(t, resp.Answer)
					if tc.want == dns.RcodeBadTime {
						require.Equal(t, uint64(signed), sig.TimeSigned)
						require.Equal(t, uint16(fudge), sig.Fudge)
						require.Equal(t, uint16(6), sig.OtherLen)
						// TsigVerify returns ErrAuth for NOTAUTH before checking the MAC.
						_, expected, err := dns.TsigGenerate(resp.Copy(), tsigSecret, mac, false)
						require.NoError(t, err)
						require.NotEmpty(t, expected)
						require.Equal(t, expected, sig.MAC)
					} else {
						require.Empty(t, sig.MAC)
						require.Zero(t, sig.MACSize)
					}
				})
			}
		})
	}
}

func exchangeTsig(t *testing.T, network, udp, tcp string, query []byte) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	switch network {
	case "https", "https3":
		addr := tcp
		client := &http.Client{}
		if network == "https3" {
			addr = udp
			tr := &http3.Transport{TLSClientConfig: generateHTTPS3TLSConfig()}
			defer tr.Close()
			client.Transport = tr
		} else {
			client.Transport = &http.Transport{TLSClientConfig: generateHTTPS3TLSConfig(), ForceAttemptHTTP2: true}
			defer client.CloseIdleConnections()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+addr+"/dns-query", bytes.NewReader(query))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/dns-message")
		res, err := client.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		wire, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return wire
	case "grpc":
		conn, err := grpc.NewClient(tcp, grpc.WithTransportCredentials(credentials.NewTLS(generateHTTPS3TLSConfig())))
		require.NoError(t, err)
		defer conn.Close()
		res, err := pb.NewDnsServiceClient(conn).Query(ctx, &pb.DnsPacket{Msg: query})
		require.NoError(t, err)
		return res.GetMsg()
	case "quic":
		conn, err := quic.DialAddr(ctx, udp, generateTLSConfig(), nil)
		require.NoError(t, err)
		defer conn.CloseWithError(0, "")
		stream, err := conn.OpenStreamSync(ctx)
		require.NoError(t, err)
		require.NoError(t, stream.SetDeadline(time.Now().Add(5*time.Second)))
		_, err = stream.Write(dnsserver.AddPrefix(query))
		require.NoError(t, err)
		require.NoError(t, stream.Close())
		reply, err := io.ReadAll(stream)
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(reply), 2)
		require.Equal(t, len(reply)-2, int(binary.BigEndian.Uint16(reply)))
		return reply[2:]
	default:
		t.Fatalf("unexpected transport %q", network)
		return nil
	}
}
