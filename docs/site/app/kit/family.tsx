import { Clay, type ClayPiece } from './clay'
import { KitLink } from './link'

type Member = 'versatile' | 'vxc' | 'vtc' | 'shinsoku' | 'mitoshi' | 'setsuzoku' | 'live'

const HOMES: Record<Member, string> = {
  versatile: 'https://versatile.sh',
  vxc: 'https://vxc.versatile.sh',
  vtc: 'https://vtc.versatile.sh',
  shinsoku: 'https://shinsoku.versatile.sh',
  mitoshi: 'https://mitoshi.versatile.sh',
  setsuzoku: 'https://setsuzoku.versatile.sh',
  live: 'https://live.versatile.sh',
}

const WORDS: Record<'en' | 'pt' | 'es', { title: string } & Record<Member, string>> = {
  en: {
    title: 'The family',
    versatile: 'Everything we build',
    vxc: 'Go tools that do not make you wait',
    vtc: 'A test suite in parts that end together',
    shinsoku: 'Runs your tasks and skips what did not change',
    mitoshi: 'What to fix first in your CI',
    setsuzoku: 'Calls an AI tool only where it is proven',
    live: 'A video room in one link',
  },
  pt: {
    title: 'A família',
    versatile: 'Tudo o que a gente constrói',
    vxc: 'Ferramentas de Go que não te deixam esperando',
    vtc: 'A suíte de testes em partes que acabam juntas',
    shinsoku: 'Roda as tarefas e pula o que não mudou',
    mitoshi: 'O que corrigir primeiro no seu CI',
    setsuzoku: 'Só chama uma ferramenta de IA onde ela foi provada',
    live: 'Uma sala de vídeo num link',
  },
  es: {
    title: 'La familia',
    versatile: 'Todo lo que construimos',
    vxc: 'Herramientas de Go que no te hacen esperar',
    vtc: 'La suite de pruebas en partes que terminan juntas',
    shinsoku: 'Ejecuta las tareas y salta lo que no cambió',
    mitoshi: 'Qué corregir primero en tu CI',
    setsuzoku: 'Solo llama a una herramienta de IA donde está probada',
    live: 'Una sala de video en un enlace',
  },
}

/** The other public products, each with its own clay object. A site gives the pieces of the others and not its own. */
export function Family({
  lang,
  pieces,
}: {
  lang: 'en' | 'pt' | 'es'
  pieces: Partial<Record<Member, ClayPiece | undefined>>
}) {
  const words = WORDS[lang]
  return (
    <nav aria-label={words.title}>
      <ul className="k-family">
        {(Object.keys(HOMES) as Member[]).map((member) => {
          const piece = pieces[member]
          return (
            piece && (
              <li key={member}>
                <KitLink href={HOMES[member]}>
                  <Clay piece={piece} size="2.75rem" />
                  <span>
                    <b>{member}</b>
                    {words[member]}
                  </span>
                </KitLink>
              </li>
            )
          )
        })}
      </ul>
    </nav>
  )
}
