// Fails if the generated API types are out of date with api/openapi.yaml.
import { readFileSync, rmSync } from "node:fs";
const [a, b] = process.argv.slice(2);
const same = readFileSync(a, "utf8") === readFileSync(b, "utf8");
rmSync(b);
if (!same) {
  console.error(`${a} is out of date. Run: npm run gen:api`);
  process.exit(1);
}
console.log("API types match openapi.yaml");
