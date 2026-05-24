package ebpf

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/ringbuf"
)

//go:generate go run github.com/cilium/ebpf/cmd/bpf2go -cc clang -cflags "-O2 -g -Wall -Werror" bpf ../../bpf/tracing.bpf.c -- -I../../include -I/usr/include/x86_64-linux-gnu

const (
	EventTcpSend = 1
	EventTcpRecv = 2
	MaxBatchSize = 1024
)

type Event struct {
	Pid          uint32
	Tid          uint32
	TimestampNs  uint64
	Comm         [16]byte
	Saddr        uint32
	Daddr        uint32
	Sport        uint16
	Dport        uint16
	Type         uint8
	PayloadLen   uint32
	Payload      [512]byte
}

type Stats struct {
	TotalEvents    uint64
	FilteredEvents uint64
	RingbufDropped uint64
	PayloadCopied  uint64
	ParseErrors    uint64
}

type TracingProg struct {
	objs      bpfObjects
	sendLink  link.Link
	recvLink  link.Link
	ringbuf   *ringbuf.Reader
	statsMap  *ebpf.Map

	eventChan chan *Event
	wg        sync.WaitGroup
	closed    int32
}

func LoadTracingProgram() (*TracingProg, error) {
	var objs bpfObjects
	if err := loadBpfObjects(&objs, nil); err != nil {
		return nil, fmt.Errorf("loading objects: %v", err)
	}

	sendLink, err := link.Kprobe("tcp_sendmsg", objs.TcpSendmsgEntry, nil)
	if err != nil {
		objs.Close()
		return nil, fmt.Errorf("linking tcp_sendmsg: %v", err)
	}

	recvLink, err := link.Kprobe("tcp_recvmsg", objs.TcpRecvmsgEntry, nil)
	if err != nil {
		sendLink.Close()
		objs.Close()
		return nil, fmt.Errorf("linking tcp_recvmsg: %v", err)
	}

	rb, err := ringbuf.NewReader(objs.Rb)
	if err != nil {
		recvLink.Close()
		sendLink.Close()
		objs.Close()
		return nil, fmt.Errorf("creating ringbuf reader: %v", err)
	}

	rb.SetDeadline(time.Time{})

	prog := &TracingProg{
		objs:      objs,
		sendLink:  sendLink,
		recvLink:  recvLink,
		ringbuf:   rb,
		statsMap:  objs.StatsMap,
		eventChan: make(chan *Event, MaxBatchSize*2),
	}

	prog.wg.Add(1)
	go prog.readLoop()

	return prog, nil
}

func (t *TracingProg) readLoop() {
	defer t.wg.Done()

	buf := make([]*Event, 0, MaxBatchSize)

	for {
		if atomic.LoadInt32(&t.closed) == 1 {
			return
		}

		record, err := t.ringbuf.Read()
		if err != nil {
			if err == ringbuf.ErrClosed {
				return
			}
			continue
		}

		if len(record.RawSample) < int(unsafe.Sizeof(Event{})) {
			continue
		}

		event := (*Event)(unsafe.Pointer(&record.RawSample[0]))

		buf = append(buf, event)

		if len(buf) >= MaxBatchSize/2 {
			for _, e := range buf {
				select {
				case t.eventChan <- e:
				default:
				}
			}
			buf = buf[:0]
		}
	}
}

func (t *TracingProg) ReadEvent() (*Event, error) {
	event, ok := <-t.eventChan
	if !ok {
		return nil, fmt.Errorf("channel closed")
	}
	return event, nil
}

func (t *TracingProg) ReadBatch(maxBatch int) ([]*Event, error) {
	batch := make([]*Event, 0, maxBatch)

	timeout := time.After(10 * time.Millisecond)

	for {
		select {
		case event, ok := <-t.eventChan:
			if !ok {
				return batch, fmt.Errorf("channel closed")
			}
			batch = append(batch, event)
			if len(batch) >= maxBatch {
				return batch, nil
			}
		case <-timeout:
			if len(batch) > 0 {
				return batch, nil
			}
			event, ok := <-t.eventChan
			if !ok {
				return nil, fmt.Errorf("channel closed")
			}
			return []*Event{event}, nil
		}
	}
}

func (t *TracingProg) GetStats() (*Stats, error) {
	var totalStats Stats
	key := uint32(0)

	numCpus := int(t.statsMap.MaxEntries())
	for i := 0; i < numCpus; i++ {
		var cpuStats Stats
		if err := t.statsMap.LookupPerCpu(key, &cpuStats); err == nil {
			totalStats.TotalEvents += cpuStats.TotalEvents
			totalStats.FilteredEvents += cpuStats.FilteredEvents
			totalStats.RingbufDropped += cpuStats.RingbufDropped
			totalStats.PayloadCopied += cpuStats.PayloadCopied
			totalStats.ParseErrors += cpuStats.ParseErrors
		}
	}

	return &totalStats, nil
}

func (t *TracingProg) Close() error {
	atomic.StoreInt32(&t.closed, 1)

	t.ringbuf.Close()
	close(t.eventChan)
	t.wg.Wait()

	t.sendLink.Close()
	t.recvLink.Close()
	return t.objs.Close()
}

func (e *Event) SrcIP() net.IP {
	ip := make(net.IP, 4)
	binary.LittleEndian.PutUint32(ip, e.Saddr)
	return net.IP(ip)
}

func (e *Event) DstIP() net.IP {
	ip := make(net.IP, 4)
	binary.LittleEndian.PutUint32(ip, e.Daddr)
	return net.IP(ip)
}

func (e *Event) CommStr() string {
	return string(e.Comm[:clen(e.Comm[:])])
}

func (e *Event) PayloadStr() string {
	return string(e.Payload[:e.PayloadLen])
}

func clen(n []byte) int {
	for i := 0; i < len(n); i++ {
		if n[i] == 0 {
			return i
		}
	}
	return len(n)
}

func init() {
	if err := rlimit.RemoveMemlock(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to set rlimit: %v\n", err)
	}
}

var rlimit = rlimitType{}

type rlimitType struct{}

func (rlimitType) RemoveMemlock() error {
	return nil
}
