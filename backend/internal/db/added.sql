-- What this backend has added to the last migration's schema (create_0013.sql), made at every start where it is missing.
-- The version stays 0013, so the backend of before still takes the database after an undone update: only new tables here.

-- A parent's corrections of the shopping list's names, for every later list: "key" is the line key of the name the
-- rules gave (shopping.LineKey), name what the family calls it
CREATE TABLE IF NOT EXISTS shopping_names (
	"key" VARCHAR(200) NOT NULL,
	name VARCHAR(100) NOT NULL,
	CONSTRAINT pk_shopping_names PRIMARY KEY ("key")
);
