#include "vmlinux.h"
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_tracing.h>
#include <bpf/bpf_core_read.h>
#include "../include/tracing.h"

char LICENSE[] SEC("license") = "Dual BSD/GPL";

#define RINGBUF_SIZE (8 * 1024 * 1024)

struct {
    __uint(type, BPF_MAP_TYPE_RINGBUF);
    __uint(max_entries, RINGBUF_SIZE);
} rb SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_PERCPU_ARRAY);
    __type(key, __u32);
    __type(value, struct stats);
    __uint(max_entries, 1);
} stats_map SEC(".maps");

static __always_inline int is_http_payload(const char *data, __u32 len) {
    if (len < 4) return 0;
    
    const char *p = data;
    
    if (__builtin_memcmp(p, "GET ", 4) == 0) return 1;
    if (__builtin_memcmp(p, "POST", 4) == 0) return 1;
    if (__builtin_memcmp(p, "PUT ", 4) == 0) return 1;
    if (__builtin_memcmp(p, "DELE", 4) == 0) return 1;
    if (__builtin_memcmp(p, "PATC", 4) == 0) return 1;
    if (__builtin_memcmp(p, "HEAD", 4) == 0) return 1;
    if (__builtin_memcmp(p, "OPTI", 4) == 0) return 1;
    if (__builtin_memcmp(p, "HTTP", 4) == 0) return 1;
    
    if (len >= 5 && __builtin_memcmp(p, "Host:", 5) == 0) return 1;
    if (len >= 11 && __builtin_memcmp(p, "User-Agent:", 11) == 0) return 1;
    if (len >= 12 && __builtin_memcmp(p, "X-B3-TraceId", 12) == 0) return 1;
    if (len >= 11 && __builtin_memcmp(p, "traceparent", 11) == 0) return 1;
    if (len >= 13 && __builtin_memcmp(p, "uber-trace-id", 13) == 0) return 1;
    
    return 0;
}

static __always_inline void update_stats(__u64 *total, __u64 *filtered, __u64 *dropped) {
    __u32 key = 0;
    struct stats *s = bpf_map_lookup_elem(&stats_map, &key);
    if (s) {
        if (total) __sync_fetch_and_add(&s->total_events, 1);
        if (filtered) __sync_fetch_and_add(&s->filtered_events, 1);
        if (dropped) __sync_fetch_and_add(&s->ringbuf_dropped, 1);
    }
}

static __always_inline void fill_event(struct event *e, struct msghdr *msg,
                                       struct sock *sk, __u8 type) {
    u32 pid_tgid = bpf_get_current_pid_tgid();
    
    e->pid = pid_tgid >> 32;
    e->tid = pid_tgid;
    e->timestamp_ns = bpf_ktime_get_ns();
    e->type = type;

    bpf_get_current_comm(&e->comm, sizeof(e->comm));

    BPF_CORE_READ_INTO(&e->saddr, sk, __sk_common.skc_rcv_saddr);
    BPF_CORE_READ_INTO(&e->daddr, sk, __sk_common.skc_daddr);
    BPF_CORE_READ_INTO(&e->sport, sk, __sk_common.skc_num);
    BPF_CORE_READ_INTO(&e->dport, sk, __sk_common.skc_dport);

    e->dport = __bpf_ntohs(e->dport);

    struct iov_iter iter;
    void *iov_base = NULL;
    size_t iov_len = 0;

    __builtin_memcpy(&iter, &msg->msg_iter, sizeof(iter));
    
    if (iter.iov) {
        BPF_CORE_READ_INTO(&iov_base, iter.iov, iov_base);
        BPF_CORE_READ_INTO(&iov_len, iter.iov, iov_len);
    }

    e->payload_len = 0;
    
    if (iov_base && iov_len > 0) {
        char filter_buf[FILTER_PAYLOAD_SIZE];
        __u32 filter_len = iov_len < FILTER_PAYLOAD_SIZE ? iov_len : FILTER_PAYLOAD_SIZE;
        
        if (bpf_probe_read_user(&filter_buf, filter_len, iov_base) == 0) {
            if (!is_http_payload(filter_buf, filter_len)) {
                return;
            }
            
            __u32 copy_len = iov_len < MAX_PAYLOAD_SIZE ? iov_len : MAX_PAYLOAD_SIZE;
            if (bpf_probe_read_user(&e->payload, copy_len, iov_base) == 0) {
                e->payload_len = copy_len;
            }
        }
    }
}

SEC("kprobe/tcp_sendmsg")
int BPF_KPROBE(tcp_sendmsg_entry, struct sock *sk, struct msghdr *msg, size_t size) {
    update_stats((void *)1, NULL, NULL);
    
    struct event *e = bpf_ringbuf_reserve(&rb, sizeof(*e), BPF_RB_FORCE_WAKEUP);
    if (!e) {
        update_stats(NULL, NULL, (void *)1);
        return 0;
    }

    fill_event(e, msg, sk, EVENT_TYPE_TCP_SEND);
    
    if (e->payload_len > 0) {
        bpf_ringbuf_submit(e, 0);
        update_stats(NULL, (void *)1, NULL);
    } else {
        bpf_ringbuf_discard(e, 0);
    }

    return 0;
}

SEC("kprobe/tcp_recvmsg")
int BPF_KPROBE(tcp_recvmsg_entry, struct sock *sk, struct msghdr *msg, size_t len,
               int nonblock, int flags, int *addr_len) {
    update_stats((void *)1, NULL, NULL);
    
    struct event *e = bpf_ringbuf_reserve(&rb, sizeof(*e), BPF_RB_FORCE_WAKEUP);
    if (!e) {
        update_stats(NULL, NULL, (void *)1);
        return 0;
    }

    fill_event(e, msg, sk, EVENT_TYPE_TCP_RECV);
    
    if (e->payload_len > 0) {
        bpf_ringbuf_submit(e, 0);
        update_stats(NULL, (void *)1, NULL);
    } else {
        bpf_ringbuf_discard(e, 0);
    }

    return 0;
}
