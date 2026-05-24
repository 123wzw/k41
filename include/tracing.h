#ifndef __TRACING_H__
#define __TRACING_H__

#include <linux/types.h>

#define TASK_COMM_LEN 16
#define MAX_PAYLOAD_SIZE 512
#define FILTER_PAYLOAD_SIZE 64

typedef enum {
    EVENT_TYPE_TCP_SEND = 1,
    EVENT_TYPE_TCP_RECV = 2,
} event_type_t;

struct event {
    __u32 pid;
    __u32 tid;
    __u64 timestamp_ns;
    char comm[TASK_COMM_LEN];
    __u32 saddr;
    __u32 daddr;
    __u16 sport;
    __u16 dport;
    __u8 type;
    __u32 payload_len;
    char payload[MAX_PAYLOAD_SIZE];
} __attribute__((packed));

struct stats {
    __u64 total_events;
    __u64 filtered_events;
    __u64 ringbuf_dropped;
    __u64 payload_copied;
    __u64 parse_errors;
} __attribute__((packed));

#endif
