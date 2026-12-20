/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
export function shellWithKey(key: string, command: string, base?: string) {
  return [
    '(',
    ...(base ? [`  export ${base}`] : []),
    "  printf 'API Key: '",
    `  IFS= read -rs ${key} || exit 1`,
    '  echo',
    `  [ -n "$${key}" ] || exit 1`,
    `  export ${key}`,
    `  ${command}`,
    ')',
  ].join('\n')
}

export function curlWithKey(
  endpoint: string,
  headers = ['Authorization: Bearer $OPENAI_API_KEY'],
  body?: unknown
) {
  const url = endpoint.replaceAll("'", "'\\''")
  const args = [
    `printf '%s\\n' ${headers.map((h) => `"${h}"`).join(' ')} | curl -sS '${url}' -H @-`,
  ]
  if (body) {
    args.push(
      `-H "Content-Type: application/json"`,
      `-d '${JSON.stringify(body, null, 2).replaceAll("'", "'\\''")}'`
    )
  }
  const code = args.join(' \\' + '\n  ')
  return shellWithKey('OPENAI_API_KEY', code)
}
