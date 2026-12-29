// SPDX-License-Identifier: Apache-2.0

#include <pthread.h>
#include <signal.h>
#include <unistd.h>

static void on_term(int signal) {
    (void)signal;
    (void)write(STDOUT_FILENO, "T", 1);
}

static void *worker(void *arg) {
    (void)arg;
    for (;;) {
        pause();
    }
}

int main(void) {
    // Bound the lifetime if the test runner itself is killed.
    alarm(30);
    struct sigaction action = {.sa_handler = on_term};
    sigemptyset(&action.sa_mask);
    pthread_t thread;
    if (sigaction(SIGTERM, &action, NULL) != 0 ||
        pthread_create(&thread, NULL, worker, NULL) != 0) {
        return 1;
    }
    // The worker keeps running while /proc lists the main thread as a zombie.
    pthread_exit(NULL);
}
