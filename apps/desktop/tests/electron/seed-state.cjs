const path = require("node:path");
const { DatabaseSync } = require("node:sqlite");

module.exports = function seedState(directory, state) {
  const database = new DatabaseSync(path.join(directory, "yobo.sqlite"));
  try {
    database.exec("CREATE TABLE state (id INTEGER PRIMARY KEY CHECK(id=1), body TEXT NOT NULL)");
    database.prepare("INSERT INTO state VALUES(1,?)").run(JSON.stringify(state));
  } finally {
    database.close();
  }
};
