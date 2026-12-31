/* hotcraft.h: optional. It lets a program choose when it is patched, and run
 * code before and after. Copy it into your project; there is nothing to link,
 * and it does nothing when the program runs without hcc. See docs/hooks.md. */
#ifndef HOTCRAFT_H
#define HOTCRAFT_H

#ifdef __cplusplus
#define HOTCRAFT_C extern "C"
#define HOTCRAFT_NOEXCEPT noexcept
#else
#define HOTCRAFT_C
#define HOTCRAFT_NOEXCEPT
#endif

/* Keeps a hook although nothing calls it. */
#if defined(__has_attribute) && defined(__ELF__)
#if __has_attribute(retain)
#define HOTCRAFT_KEEP __attribute__((used, retain, visibility("hidden")))
#endif
#endif
#ifndef HOTCRAFT_KEEP
#define HOTCRAFT_KEEP __attribute__((used, visibility("hidden")))
#endif

typedef struct hotcraft_patch {
	int count; /* functions with new code */
	const char *const *functions;
	int type_count; /* types with a new layout, see HOTCRAFT_CARRIES */
	const char *const *types;
	int failed; /* only after: nothing was patched after all */
} hotcraft_patch;

#ifdef __cplusplus
extern "C" {
#endif

/* Set by hcc. */
__attribute__((weak, visibility("hidden"))) void (*volatile hotcraft_at_frame)(void);

/* Now is a safe moment. A program that calls this is only patched during a
 * call. Call it once per frame, from the main loop. */
__attribute__((weak, noinline, visibility("hidden"))) void hotcraft_frame(void);
void hotcraft_frame(void) {
	void (*f)(void) = hotcraft_at_frame;
	if (f) f();
}

#ifdef __cplusplus
}
#endif

/* HOTCRAFT_BEFORE_PATCH(name) { ... } runs with the old code, and
 * HOTCRAFT_AFTER_PATCH(name) { ... } with the new code. Both get
 * const hotcraft_patch *patch. */
#define HOTCRAFT_HOOK(name) \
	HOTCRAFT_C HOTCRAFT_KEEP void name(const hotcraft_patch *patch) HOTCRAFT_NOEXCEPT; \
	HOTCRAFT_C void name(const hotcraft_patch *patch __attribute__((unused))) HOTCRAFT_NOEXCEPT
#define HOTCRAFT_BEFORE_PATCH(name) HOTCRAFT_HOOK(hotcraft_before_##name)
#define HOTCRAFT_AFTER_PATCH(name) HOTCRAFT_HOOK(hotcraft_after_##name)

/* HOTCRAFT_CARRIES(type); promises that the hooks save and make again every
 * object of the type when its layout changes, so hcc doesn't refuse that. */
#define HOTCRAFT_CARRIES(...) HOTCRAFT_CARRIES_AT(__LINE__, __VA_ARGS__)
#define HOTCRAFT_CARRIES_AT(line, ...) HOTCRAFT_CARRIES_LINE(line, __VA_ARGS__)
#define HOTCRAFT_CARRIES_LINE(line, ...) \
	static __attribute__((used)) __VA_ARGS__ *hotcraft_carries_##line = 0

/* For hooks: whether the layout of a type changed. The name is as hcc shows it. */
static __inline__ __attribute__((unused)) int hotcraft_changed(const hotcraft_patch *patch, const char *type) {
	int i, j;
	for (i = 0; i < patch->type_count; i++) {
		for (j = 0; type[j] && type[j] == patch->types[i][j]; j++) {
		}
		if (type[j] == patch->types[i][j]) return 1;
	}
	return 0;
}

#endif
