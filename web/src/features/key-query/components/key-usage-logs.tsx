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
import { useTranslation } from 'react-i18next'

import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { formatNumber, formatQuota, formatTimestampToDate } from '@/lib/format'

import type { KeyUsageLog } from '../api'

type KeyUsageLogsProps = {
  logs: KeyUsageLog[]
}

/** Recent billed calls of the key (no channel, group or pricing details) */
export function KeyUsageLogs(props: KeyUsageLogsProps) {
  const { t } = useTranslation()

  return (
    <Card>
      <CardHeader>
        <CardTitle className='text-base'>
          {t('Recent calls (latest {{count}})', { count: props.logs.length })}
        </CardTitle>
      </CardHeader>
      <CardContent>
        {props.logs.length === 0 ? (
          <p className='text-muted-foreground py-6 text-center text-sm'>
            {t('No calls yet')}
          </p>
        ) : (
          <div className='overflow-x-auto'>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('Time')}</TableHead>
                  <TableHead>{t('Model')}</TableHead>
                  <TableHead className='text-right'>{t('Input')}</TableHead>
                  <TableHead className='text-right'>{t('Output')}</TableHead>
                  <TableHead className='text-right'>{t('Cost')}</TableHead>
                  <TableHead className='text-right'>{t('Duration')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {props.logs.map((log) => (
                  <TableRow key={log.id}>
                    <TableCell className='whitespace-nowrap'>
                      {formatTimestampToDate(log.created_at)}
                    </TableCell>
                    <TableCell className='font-mono text-xs'>
                      {log.model_name}
                      {log.is_stream && (
                        <span className='text-muted-foreground ml-1'>
                          ({t('Streamed')})
                        </span>
                      )}
                    </TableCell>
                    <TableCell className='text-right tabular-nums'>
                      {formatNumber(log.prompt_tokens)}
                    </TableCell>
                    <TableCell className='text-right tabular-nums'>
                      {formatNumber(log.completion_tokens)}
                    </TableCell>
                    <TableCell className='text-right tabular-nums'>
                      {formatQuota(log.quota)}
                    </TableCell>
                    <TableCell className='text-right tabular-nums'>
                      {t('{{seconds}}s', { seconds: log.use_time })}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </CardContent>
    </Card>
  )
}
