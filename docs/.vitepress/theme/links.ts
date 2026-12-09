export const repository = 'https://github.com/WendellAdriel/pico'

export const issuesLink = `${repository}/issues`

export function editLink(relativePath: string): string {
  return `${repository}/edit/main/docs/${relativePath}`
}
