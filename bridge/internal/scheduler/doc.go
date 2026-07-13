// Package scheduler implements fair per-conversation FIFO lanes under a
// global concurrency limit. Completion releases the lane and dispatches the
// next eligible job; cancellation never bypasses the durable job owner.
package scheduler
