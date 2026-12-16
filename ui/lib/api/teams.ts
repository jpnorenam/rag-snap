import { deleteSync, getSync, postSync } from "./envelope";

// Teams, grants and instance roles (GET/POST/DELETE /1.0/teams*,
// /1.0/knowledge/{name}/grants, /1.0/grants). The daemon serves them only with
// OpenFGA authorization; check teamsEnabled() first.

// TeamAccess is the caller's access to a team.
export interface TeamAccess {
  maintain: boolean;
  curate: boolean;
}

// Team is a team as listed by GET /1.0/teams.
export interface Team {
  name: string;
  access: TeamAccess;
}

// Grant is one direct grant: a relation held by a subject, in grant syntax
// (group:<name>, user:<sub>, team:<team>, or *).
export interface Grant {
  relation: string;
  subject: string;
}

// TeamDetail is GET /1.0/teams/{team}.
export interface TeamDetail extends Team {
  grants: Grant[];
  knowledge_bases: string[];
}

// InheritedGrant is access to a base that comes from a role on its team.
export interface InheritedGrant {
  relation: string;
  subject: string;
  via: string;
}

// KnowledgeGrants is GET /1.0/knowledge/{name}/grants.
export interface KnowledgeGrants {
  name: string;
  team: string | null;
  direct: Grant[];
  inherited: InheritedGrant[];
}

const teamPath = (team: string) => `/1.0/teams/${encodeURIComponent(team)}`;
const kbGrantsPath = (name: string) => `/1.0/knowledge/${encodeURIComponent(name)}/grants`;

// listTeams lists the caller's teams (every team for administrators), by name.
export async function listTeams(): Promise<Team[]> {
  const teams = await getSync<Team[] | null>("/1.0/teams");
  return (teams ?? []).sort((a, b) => a.name.localeCompare(b.name));
}

// createTeam creates a team. Without maintainers the caller becomes one.
export async function createTeam(name: string, maintainers?: string[]): Promise<Team> {
  return postSync<Team>("/1.0/teams", {
    name,
    maintainers: maintainers && maintainers.length > 0 ? maintainers : undefined,
  });
}

export async function getTeam(team: string): Promise<TeamDetail> {
  const t = await getSync<TeamDetail>(teamPath(team));
  return { ...t, grants: t.grants ?? [], knowledge_bases: t.knowledge_bases ?? [] };
}

export async function deleteTeam(team: string): Promise<void> {
  await deleteSync(teamPath(team));
}

export async function addTeamGrant(team: string, grant: Grant): Promise<void> {
  await postSync(`${teamPath(team)}/grants`, grant);
}

export async function removeTeamGrant(team: string, grant: Grant): Promise<void> {
  await deleteSync(`${teamPath(team)}/grants`, grant);
}

export async function getKnowledgeGrants(name: string): Promise<KnowledgeGrants> {
  const g = await getSync<KnowledgeGrants>(kbGrantsPath(name));
  return { ...g, direct: g.direct ?? [], inherited: g.inherited ?? [] };
}

export async function addKnowledgeGrant(name: string, grant: Grant): Promise<void> {
  await postSync(kbGrantsPath(name), grant);
}

export async function removeKnowledgeGrant(name: string, grant: Grant): Promise<void> {
  await deleteSync(kbGrantsPath(name), grant);
}

export async function listInstanceGrants(): Promise<Grant[]> {
  return (await getSync<Grant[] | null>("/1.0/grants")) ?? [];
}

export async function addInstanceGrant(grant: Grant): Promise<void> {
  await postSync("/1.0/grants", grant);
}

export async function removeInstanceGrant(grant: Grant): Promise<void> {
  await deleteSync("/1.0/grants", grant);
}
