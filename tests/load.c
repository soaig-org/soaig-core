// Loaded into wrk by docker/load.Dockerfile. wrk reads the wall clock: when a virtual
// machine sets it back, wrk reports the requests in flight as timeouts. The clock below
// never goes back.
#include <sys/time.h>
#include <time.h>

int gettimeofday(struct timeval *tv, void *tz) {
  struct timespec now;
  (void)tz;
  clock_gettime(CLOCK_MONOTONIC, &now);
  tv->tv_sec = now.tv_sec;
  tv->tv_usec = now.tv_nsec / 1000;
  return 0;
}
