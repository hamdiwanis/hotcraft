#include "game.h"
#include <cstring>

// #  ground   =  bricks   ^  spikes   o  coin   s  slime   F  flag
static const char *const level[] = {
	"                                                                                ",
	"                                                                                ",
	"                                  o o                                           ",
	"               o                  ===        o o                                ",
	"          o   ===      o                    =====         o         o           ",
	"         ===          ===     o         o                ===       ===    o     ",
	"                 s                 s            s                        ===  F ",
	"###################  ######^^########  ############^^#########  ################",
	"###################  ################  #######################  ################",
};

int level_width() { return (int)strlen(level[0]); }

char tile_at(float x, float y) {
	int column = (int)(x / tile), row = (int)(y / tile);
	if (x < 0 || column >= level_width()) return '#';
	if (y < 0 || row >= 9) return ' ';
	return level[row][column];
}

void enter_level(Game &game) {
	game.hero = {{90, 300}, {0, 0}, false, 1};
	game.slimes.clear();
	game.coins.clear();
	for (int row = 0; row < 9; row++)
		for (int column = 0; column < level_width(); column++) {
			Vec at = {(column + 0.5f) * tile, (row + 0.5f) * tile};
			if (level[row][column] == 's') game.slimes.push_back({at, -60, false});
			if (level[row][column] == 'o') game.coins.push_back({at, false});
		}
}
