/** The languages every site is written in. */
export type Tongue = 'en' | 'pt';

/** One product: its name, its address and the one sentence that says what it is, the same words wherever it stands. */
export type Member = { id: string; name: string; url: string; sentence: Record<Tongue, string> };

/** Everything Versatile makes. This file has the same bytes in every site: change it in all of them. */
export const family = [
  {
    id: 'versatile',
    name: 'Versatile',
    url: 'https://versatile.sh',
    sentence: {
      en: 'Versatile makes tools for developers that are adaptable, extensible and agnostic. Each one works alone, reads the configuration you already have and plugs into any stack.',
      pt: 'A Versatile faz ferramentas para quem programa: adaptáveis, extensíveis e agnósticas. Cada uma funciona sozinha, lê a configuração que você já tem e se encaixa em qualquer stack.',
    },
  },
  {
    id: 'vxc',
    name: 'vxc',
    url: 'https://vxc.versatile.sh',
    sentence: {
      en: 'vxc is a Go toolkit. Its linter reads your golangci-lint config and its formatter writes what gofmt writes, in a fraction of the time.',
      pt: 'O vxc é um conjunto de ferramentas para Go. O linter lê a sua configuração do golangci-lint e o formatador escreve o que o gofmt escreve, numa fração do tempo.',
    },
  },
  {
    id: 'mitoshi',
    name: 'Mitoshi',
    url: 'https://mitoshi.versatile.sh',
    sentence: {
      en: 'Mitoshi is an open source dashboard for GitHub Actions. It shows why a pipeline is slow and why it failed.',
      pt: 'O Mitoshi é um painel de código aberto para o GitHub Actions. Ele mostra por que uma pipeline está lenta e por que ela falhou.',
    },
  },
  {
    id: 'vtc',
    name: 'vtc',
    url: 'https://vtc.versatile.sh',
    sentence: {
      en: 'vtc is a test coordinator. It splits a test suite into parts that end together and proves that no test was lost.',
      pt: 'O vtc é um coordenador de testes. Ele divide uma suíte de testes em partes que terminam juntas e prova que nenhum teste se perdeu.',
    },
  },
  {
    id: 'shinsoku',
    name: 'shinsoku',
    url: 'https://shinsoku.versatile.sh',
    sentence: {
      en: 'shinsoku is a task runner. It runs what changed, skips what did not, and serves a stored result only after it has agreed with real runs.',
      pt: 'O shinsoku é um executor de tarefas. Ele roda o que mudou, pula o que não mudou e só entrega um resultado guardado depois que ele bateu com execuções reais.',
    },
  },
  {
    id: 'setsuzoku',
    name: 'Setsuzoku',
    url: 'https://setsuzoku.versatile.sh',
    sentence: {
      en: 'Setsuzoku is a tool switch for coding agents. It calls a tool that saves tokens only where tests have shown that it saves and loses nothing.',
      pt: 'O Setsuzoku é um interruptor de ferramentas para agentes de código. Só chama a que economiza tokens onde os testes mostraram que ela economiza e não perde nada.',
    },
  },
  {
    id: 'bench',
    name: 'The bench',
    url: 'https://bench.versatile.sh',
    sentence: {
      en: 'The bench measures which tools really make an AI coding agent cheaper, on whole jobs, with every result published.',
      pt: 'O bench mede quais ferramentas deixam mesmo mais barato um agente de código com IA, em trabalhos inteiros, com todos os resultados publicados.',
    },
  },
  {
    id: 'live',
    name: 'live',
    url: 'https://live.versatile.sh',
    sentence: {
      en: 'live is a video room in one link: screen, voice and camera in the browser, without an account.',
      pt: 'O live é uma sala de vídeo em um link: tela, voz e câmera no navegador, sem conta.',
    },
  },
] as const satisfies readonly Member[];

/** The products, by the short name that the sites use for them. */
export type FamilyId = (typeof family)[number]['id'];

/** One product of the family. */
export const member = (id: FamilyId) => family.find((one) => one.id === id)!;

/** Versatile as structured data: one node, the same on every site, which every other node names by its id. */
export const organization = {
  '@type': 'Organization',
  '@id': 'https://versatile.sh/#organization',
  name: 'Versatile',
  url: 'https://versatile.sh/',
  description: member('versatile').sentence.en,
  logo: { '@type': 'ImageObject', url: 'https://versatile.sh/apple-icon.png', width: 180, height: 180 },
  email: 'hello@versatile.sh',
  sameAs: ['https://github.com/versatile-sh', 'https://x.com/versatile_sh', 'https://bsky.app/profile/versatile.sh', 'https://discord.gg/h92jrzRK2H'],
} as const;
