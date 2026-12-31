#include "rows.h"
#include "tables.h"

static const int levels[2] = {3, 5};
static const int prices[2] = {10, 20};
static const int waves[2] = {1, 2};
static const int lives[2] = {7, 8};
static const int bonus[2] = {30, 40};
static const int steps[2] = {4, 6};
static const int rows[2] = {12, 14};
static const int choices[2] = {50, 60};
static const char title[] = "one";

const int *first_level() { return levels + 1; }
const int *price_list() { return prices; }
const int *wave_list() { return waves; }
const int *lives_list() { return lives; }
const int *bonus_list() { return bonus; }
const int *step_list() { return steps; }
const int *row_list() { return rows; }
const int *choice_list() { return choices; }
const char *title_of() { return title; }
