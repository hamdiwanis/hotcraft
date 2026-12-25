#pragma once
#ifdef __cplusplus
extern "C" {
#endif
struct part {
	int width;
};
int part_width(void);
const char *part_title(void);
int util_count(void);
int part_count(void);
#ifdef __cplusplus
}
#endif
