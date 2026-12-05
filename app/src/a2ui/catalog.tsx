import { z } from "zod";
import { Catalog } from "@a2ui/web_core";
import { CommonSchemas } from "@a2ui/web_core/v1_0";
import { createComponentImplementation } from "@a2ui/react";

// Axpace 작업환경 카드 전용 A2UI 카탈로그 (v1.0).
// 텍스트는 모두 일반 텍스트로만 그린다. 마크다운·HTML·URL 이미지는 받지 않는다.

export const ENV_CARD_CATALOG_ID = "https://axpace.app/catalogs/env-card/v1.json";

type ChildRef = string | { id: string; basePath: string };
const renderChildren = (
  children: ChildRef[] | undefined,
  buildChild: (id: string, basePath?: string) => React.ReactNode,
) =>
  (children ?? []).map((c) =>
    typeof c === "string" ? (
      <div key={c} className="a2-slot">{buildChild(c)}</div>
    ) : (
      <div key={c.id + c.basePath} className="a2-slot">{buildChild(c.id, c.basePath)}</div>
    ),
  );

const CardApi = {
  name: "EnvCard",
  schema: z.object({ child: CommonSchemas.ComponentId }),
};
const EnvCard = createComponentImplementation(CardApi, ({ props, buildChild }) => (
  <article className="a2-card">{props.child ? buildChild(props.child as string) : null}</article>
));

const StackApi = {
  name: "Stack",
  schema: z.object({
    children: CommonSchemas.ChildList,
    direction: z.enum(["column", "row"]).optional(),
    gap: z.enum(["sm", "md", "lg"]).optional(),
  }),
};
const Stack = createComponentImplementation(StackApi, ({ props, buildChild }) => (
  <div className={`a2-stack a2-${props.direction ?? "column"} a2-gap-${props.gap ?? "md"}`}>
    {renderChildren(props.children as ChildRef[] | undefined, buildChild)}
  </div>
));

const HeadingApi = {
  name: "Heading",
  schema: z.object({ text: CommonSchemas.DynamicString, level: z.enum(["1", "2"]).optional() }),
};
const Heading = createComponentImplementation(HeadingApi, ({ props }) =>
  props.level === "1" ? <h2 className="a2-h1">{props.text}</h2> : <h3 className="a2-h2">{props.text}</h3>,
);

const TextApi = {
  name: "Body",
  schema: z.object({ text: CommonSchemas.DynamicString, tone: z.enum(["body", "muted"]).optional() }),
};
const Body = createComponentImplementation(TextApi, ({ props }) => (
  <p className={props.tone === "muted" ? "a2-text a2-muted" : "a2-text"}>{props.text}</p>
));

const ChipApi = {
  name: "Chip",
  schema: z.object({
    label: CommonSchemas.DynamicString,
    detail: CommonSchemas.DynamicString.optional(),
    emphasis: z.boolean().optional(),
    hint: CommonSchemas.DynamicString.optional(),
  }),
};
const Chip = createComponentImplementation(ChipApi, ({ props }) => (
  <span className={props.emphasis ? "a2-chip a2-chip-strong" : "a2-chip"} title={props.hint || undefined}>
    {props.label}
    {props.detail ? <small>{props.detail}</small> : null}
  </span>
));

const SectionApi = {
  name: "Section",
  schema: z.object({
    title: CommonSchemas.DynamicString,
    count: z.number().optional(),
    child: CommonSchemas.ComponentId,
  }),
};
const Section = createComponentImplementation(SectionApi, ({ props, buildChild }) => (
  <section className="a2-section">
    <header>
      <span>{props.title}</span>
      {props.count !== undefined ? <em>{props.count}</em> : null}
    </header>
    {props.child ? buildChild(props.child as string) : null}
  </section>
));

const ListApi = {
  name: "Bullets",
  schema: z.object({ items: CommonSchemas.DynamicStringList }),
};
const Bullets = createComponentImplementation(ListApi, ({ props }) => (
  <ul className="a2-bullets">
    {((props.items as string[] | undefined) ?? []).map((t, i) => (
      <li key={i}>{t}</li>
    ))}
  </ul>
));

const AdeApi = {
  name: "AdeItem",
  schema: z.object({
    name: CommonSchemas.DynamicString,
    version: CommonSchemas.DynamicString.optional(),
    primary: z.boolean().optional(),
    agents: CommonSchemas.DynamicStringList.optional(),
    features: CommonSchemas.DynamicStringList.optional(),
    note: CommonSchemas.DynamicString.optional(),
    primaryLabel: CommonSchemas.DynamicString.optional(),
    runsLabel: CommonSchemas.DynamicString.optional(),
  }),
};
const AdeItem = createComponentImplementation(AdeApi, ({ props }) => {
  const agents = (props.agents as string[] | undefined) ?? [];
  const features = (props.features as string[] | undefined) ?? [];
  return (
    <div className={props.primary ? "a2-ade a2-ade-primary" : "a2-ade"}>
      <div className="a2-ade-head">
        <span className="a2-ade-name">{props.name}</span>
        {props.version ? <span className="a2-ade-ver">{props.version}</span> : null}
        {props.primary ? <span className="a2-ade-badge">{props.primaryLabel || "주 환경"}</span> : null}
      </div>
      {agents.length ? (
        <div className="a2-ade-agents">
          <span className="a2-ade-k">{props.runsLabel || "실행"}</span>
          <span>{agents.join(", ")}</span>
        </div>
      ) : null}
      {features.length ? (
        <ul className="a2-ade-features">
          {features.map((f, i) => (
            <li key={i}>{f}</li>
          ))}
        </ul>
      ) : null}
      {props.note ? <p className="a2-ade-note">{props.note}</p> : null}
    </div>
  );
});

const SkillGroupApi = {
  name: "SkillGroup",
  schema: z.object({
    title: CommonSchemas.DynamicString,
    installable: z.boolean().optional(),
    skills: CommonSchemas.DynamicStringList,
    badge: CommonSchemas.DynamicString.optional(),
  }),
};
const SkillGroup = createComponentImplementation(SkillGroupApi, ({ props }) => {
  const skills = (props.skills as string[] | undefined) ?? [];
  return (
    <div className="a2-sg">
      <div className="a2-sg-head">
        <span className={props.installable ? "a2-sg-src" : "a2-sg-src a2-sg-src-none"}>{props.title}</span>
        <span className="a2-sg-count">{skills.length}</span>
        {props.installable ? <span className="a2-sg-badge">{props.badge || "설치 가능"}</span> : null}
      </div>
      <div className="a2-sg-chips">
        {skills.map((n) => (
          <span key={n} className="a2-chip">{n}</span>
        ))}
      </div>
    </div>
  );
});

const StatApi = {
  name: "Stat",
  schema: z.object({ label: CommonSchemas.DynamicString, value: CommonSchemas.DynamicString }),
};
const Stat = createComponentImplementation(StatApi, ({ props }) => (
  <div className="a2-stat">
    <span className="a2-stat-value">{props.value}</span>
    <span className="a2-stat-label">{props.label}</span>
  </div>
));

export const envCardCatalog = new Catalog(ENV_CARD_CATALOG_ID, "1.0", [
  Stat,
  AdeItem,
  SkillGroup,
  EnvCard,
  Stack,
  Heading,
  Body,
  Chip,
  Section,
  Bullets,
]);
