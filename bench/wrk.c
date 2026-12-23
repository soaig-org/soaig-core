// Loaded into wrk by docker/bench.Dockerfile, to correct two of its measures:
// - wrk reads the wall clock. When a virtual machine sets it back, wrk reports the
//   requests in flight as timeouts. The clock below never goes back.
// - A new connection never resumes the TLS session of the previous one: it always
//   does the whole handshake, as a new client.
#define _GNU_SOURCE
#include <dlfcn.h>
#include <openssl/ssl.h>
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

// wrk calls it before it connects again.
int SSL_clear(SSL *ssl) {
  int (*clear)(SSL *) = dlsym(RTLD_NEXT, "SSL_clear");
  int result = clear(ssl);
  SSL_set_session(ssl, NULL);
  return result;
}
