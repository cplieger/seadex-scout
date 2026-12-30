import { readFileSync } from "node:fs";

import { configure, getActionLog, subscribeToActions } from "@cplieger/reactive/actions";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ACTIONS, declareAction, type Declared } from "./actions-boot.js";

interface Schema {
  readonly type?: string | readonly string[];
  readonly enum?: readonly unknown[];
  readonly $ref?: string;
  readonly items?: Schema;
  readonly properties?: Readonly<Record<string, Schema>>;
  readonly additionalProperties?: Schema | boolean;
  readonly oneOf?: readonly Schema[];
  readonly anyOf?: readonly Schema[];
  readonly allOf?: readonly Schema[];
}

const openapi = JSON.parse(
  readFileSync(new URL("../../internal/wirespec/openapi.gen.json", import.meta.url), "utf8"),
) as { components: { schemas: Record<string, Schema> } };

// A credential-shaped field name; the same pattern the Go wire test walks.
const SECRET_NAME = /key|token|secret|password|passkey/u;

// Fields the pattern names that carry an identity, never a credential.
const NOT_SECRET = new Map([
  ["Copy.release_key", "a release's identity"],
  ["CopyRelease.release_key", "a release's identity"],
  ["Dismissal.release_key", "the release a dismissal was made against"],
  ["CopyDismissal.release_key", "the release a dismissal was made against"],
  ["LibraryCopy.release_key", "a release's identity"],
  ["ReleaseItem.key", "a feed item's identity"],
]);

function refName(s: Schema): string | undefined {
  return s.$ref?.slice("#/components/schemas/".length);
}

// The string fields of `type` and every type it holds whose name is on the secret-name list.
function secretFields(
  schemas: Readonly<Record<string, Schema>>,
  type: string,
  seen = new Set<string>(),
): string[] {
  const schema = schemas[type];
  if (schema === undefined || seen.has(type)) {
    return [];
  }
  seen.add(type);
  return walk(schemas, schema, type, undefined, seen);
}

// `field` is the property `s` sits under: a list item, a map value or a union member keeps it.
function walk(
  schemas: Readonly<Record<string, Schema>>,
  s: Schema,
  owner: string,
  field: string | undefined,
  seen: Set<string>,
): string[] {
  const ref = refName(s);
  if (ref !== undefined) {
    return secretFields(schemas, ref, seen);
  }
  const map = typeof s.additionalProperties === "object" ? [s.additionalProperties] : [];
  const nested = [
    ...(s.items === undefined ? [] : [s.items]),
    ...map,
    ...(s.oneOf ?? []),
    ...(s.anyOf ?? []),
    ...(s.allOf ?? []),
  ].flatMap((inner) => walk(schemas, inner, owner, field, seen));
  const props = Object.entries(s.properties ?? {}).flatMap(([f, inner]) =>
    walk(schemas, inner, owner, f, seen),
  );
  const name = `${owner}.${field ?? ""}`;
  const isSecret =
    field !== undefined &&
    s.type === "string" &&
    s.enum === undefined &&
    SECRET_NAME.test(field) &&
    !NOT_SECRET.has(name);
  return [...nested, ...props, ...(isSecret ? [name] : [])];
}

// An action carrying a secret must keep it out of the log and out of its default error text.
function unguarded(
  declared: readonly Declared[],
  schemas: Readonly<Record<string, Schema>>,
): string[] {
  return declared
    .filter((d) => d.wire.some((t) => secretFields(schemas, t).length > 0))
    .filter((d) => !d.sensitive || d.error !== false)
    .map((d) => d.name);
}

const fixtureSchemas = {
  ...openapi.components.schemas,
  FixtureMint: { type: "object", properties: { label: { type: "string" } } },
  FixtureMinted: { type: "object", properties: { token: { type: "string" } } },
  FixtureUnion: {
    oneOf: [
      { $ref: "#/components/schemas/FixtureMint" },
      { type: "object", properties: { token: { type: "string" } } },
    ],
  },
  FixtureRefUnion: { anyOf: [{ $ref: "#/components/schemas/FixtureMinted" }] },
  FixtureMap: {
    type: "object",
    properties: {
      tokens: { type: "object", additionalProperties: { type: "string" } },
      by_arr: {
        type: "object",
        additionalProperties: { $ref: "#/components/schemas/FixtureMinted" },
      },
    },
  },
};

const SENTINEL = "sentinel-0b5e7d";

const fixture = (over: { sensitive?: true; error?: false }): Declared =>
  declareAction<{ password: string }, unknown>(
    {
      name: "fixture.mint",
      request: (args) => ({ method: "POST", path: "/api/fixture", body: args }),
      ...over,
    },
    ["FixtureMint", "FixtureMinted"],
  );

describe("the secret-name list", () => {
  it("names a credential field in a wire type and passes over a state or an identity", () => {
    expect(secretFields(fixtureSchemas, "FixtureMinted")).toEqual(["FixtureMinted.token"]);
    expect(secretFields(fixtureSchemas, "View_ArrConnection")).toEqual([]);
    expect(secretFields(fixtureSchemas, "Library")).toEqual([]);
  });

  it("names a credential field in a union member or a map value", () => {
    expect(secretFields(fixtureSchemas, "FixtureUnion")).toEqual(["FixtureUnion.token"]);
    expect(secretFields(fixtureSchemas, "FixtureRefUnion")).toEqual(["FixtureMinted.token"]);
    expect(secretFields(fixtureSchemas, "FixtureMap")).toEqual([
      "FixtureMap.tokens",
      "FixtureMinted.token",
    ]);
  });

  it("allows only fields the wire types still declare", () => {
    for (const name of NOT_SECRET.keys()) {
      const [type, field] = name.split(".") as [string, string];
      expect(openapi.components.schemas[type]?.properties?.[field], name).toBeDefined();
    }
  });
});

describe("sensitive actions", () => {
  it("every declared action whose wire types carry a secret is sensitive with no error text", () => {
    expect(unguarded(ACTIONS, openapi.components.schemas)).toEqual([]);
  });

  it("an action carrying a secret without sensitive and error: false is refused", () => {
    expect(unguarded([fixture({})], fixtureSchemas)).toEqual(["fixture.mint"]);
    expect(unguarded([fixture({ sensitive: true })], fixtureSchemas)).toEqual(["fixture.mint"]);
    expect(unguarded([fixture({ sensitive: true, error: false })], fixtureSchemas)).toEqual([]);
  });

  describe("dispatched with sentinel values", () => {
    let heard: string[] = [];
    let stop = (): void => undefined;
    beforeEach(() => {
      configure({});
      heard = [];
      stop = subscribeToActions((instance) => {
        heard.push(JSON.stringify(instance));
      });
    });
    afterEach(() => {
      stop();
    });

    async function dispatchBoth(d: Declared): Promise<string> {
      // The fixture's route is no row of the API, so a stub answers it: a token, then a refusal.
      const answers = [
        Response.json({ token: SENTINEL }),
        Response.json(
          { code: "bad_body", message: `refused ${SENTINEL}`, remediation: "", request_id: "r" },
          { status: 400 },
        ),
      ];
      vi.stubGlobal("location", new URL("http://localhost/"));
      vi.stubGlobal("fetch", () => {
        const next = answers.shift();
        return next === undefined
          ? Promise.reject(new Error("a third request"))
          : Promise.resolve(next);
      });
      await d.action.dispatch({ password: SENTINEL } as never);
      await d.action.dispatch({ password: SENTINEL } as never);
      return heard.join("\n") + JSON.stringify(getActionLog());
    }

    it("a sensitive action leaves no sentinel in a listener or the action log", async () => {
      const sensitive = [...ACTIONS, fixture({ sensitive: true, error: false })].filter(
        (d) => d.sensitive,
      );
      for (const d of sensitive) {
        expect(await dispatchBoth(d), d.name).not.toContain(SENTINEL);
      }
    });

    it("an action that is not sensitive shows the sentinel, so the check can fail", async () => {
      expect(await dispatchBoth(fixture({ error: false }))).toContain(SENTINEL);
    });
  });
});
