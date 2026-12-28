import express from "express";
import pg from "pg";

const db = new pg.Pool({
  connectionString: process.env.DATABASE_URL,
  max: 10,
});
await db.query(
  "CREATE TABLE IF NOT EXISTS notes (id serial PRIMARY KEY, body text NOT NULL)",
);

const app = express();
app.use(express.json());

app.get("/healthz", (req, res) => res.send("ok"));

app.get("/notes", async (req, res) => {
  const { rows } = await db.query("SELECT * FROM notes ORDER BY id DESC LIMIT 50");
  res.json(rows);
});

app.post("/notes", async (req, res) => {
  const { rows } = await db.query(
    "INSERT INTO notes (body) VALUES ($1) RETURNING *",
    [req.body.body],
  );
  res.status(201).json(rows[0]);
});

const server = app.listen(3000, "0.0.0.0", () => console.log("listening on 3000"));

process.on("SIGTERM", () => {
  server.close(async () => {
    await db.end();
    process.exit(0);
  });
});
