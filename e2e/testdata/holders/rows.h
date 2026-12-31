#pragma once

#ifdef __cplusplus
extern "C" {
#endif
extern volatile int row;
const int *row_list(void);
void *counting(void *);
#ifdef __cplusplus
}
#endif
