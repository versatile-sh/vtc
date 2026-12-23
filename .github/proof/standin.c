#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <time.h>
#include <unistd.h>

static long long now(void) {
  struct timespec t;
  clock_gettime(CLOCK_REALTIME, &t);
  return t.tv_sec * 1000000000LL + t.tv_nsec;
}

int main(int argc, char **argv) {
  long long start = now();
  const char *count = getenv("STANDIN_TESTS"), *file = getenv("STANDIN_LOG");
  char text[8192];
  if (argc < 3 || !count || !file) return 2;
  int tests = atoi(count), specs = argc - 2;
  snprintf(text, sizeof text, "%s/junit.xml", argv[1]);
  FILE *out = fopen(text, "w");
  if (!out) return 2;
  fprintf(out, "<testsuites id=\"\" name=\"\" tests=\"%d\" failures=\"0\" skipped=\"0\" errors=\"0\" time=\"1.5\">\n", tests * specs);
  for (int i = 2; i < argc; i++) {
    fprintf(out, "<testsuite name=\"%s\" timestamp=\"2026-12-01T00:00:00.000Z\" hostname=\"chromium\" tests=\"%d\" failures=\"0\" skipped=\"0\" time=\"12.345\" errors=\"0\">\n", argv[i], tests);
    for (int t = 0; t < tests; t++)
      fprintf(out, "<testcase name=\"checkout › pays with a saved card and sees receipt %d\" classname=\"%s\" time=\"1.543\">\n</testcase>\n", t, argv[i]);
    fputs("</testsuite>\n", out);
  }
  fputs("</testsuites>\n", out);
  if (fclose(out)) return 2;
  int log = open(file, O_WRONLY | O_APPEND | O_CREAT, 0600);
  int size = snprintf(text, sizeof text, "%lld %lld %d %s\n", start, now(), specs, argv[2]);
  return log < 0 || size >= (int)sizeof text || write(log, text, size) != size ? 2 : 0;
}
