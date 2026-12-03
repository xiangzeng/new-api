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
import { ListChecks, Plus, Route } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'

import { useApiKeys } from './api-keys-provider'

export function ApiKeysPrimaryButtons() {
  const { t } = useTranslation()
  const {
    setOpen,
    setBatchManageTargets,
    deliveryEndpointOptions,
    deliveryEndpoints,
    setDeliveryEndpointUrls,
  } = useApiKeys()
  const selectedUrls = deliveryEndpoints.map((endpoint) => endpoint.url)

  // At least one line stays selected so the delivery info always has a Base URL
  const toggleEndpoint = (url: string, checked: boolean) => {
    const next = checked
      ? [...selectedUrls, url]
      : selectedUrls.filter((selected) => selected !== url)
    if (next.length === 0) return
    setDeliveryEndpointUrls(next)
  }

  return (
    <div className='flex gap-2'>
      <DropdownMenu>
        <DropdownMenuTrigger render={<Button variant='outline' size='sm' />}>
          <Route className='h-4 w-4' aria-hidden='true' />
          {t('Delivery lines')}
        </DropdownMenuTrigger>
        <DropdownMenuContent align='end' className='w-72'>
          <DropdownMenuGroup>
            <DropdownMenuLabel>
              {t('Base URLs included in delivery info')}
            </DropdownMenuLabel>
            {deliveryEndpointOptions.map((option) => (
              <DropdownMenuCheckboxItem
                key={option.url}
                checked={selectedUrls.includes(option.url)}
                onCheckedChange={(checked) =>
                  toggleEndpoint(option.url, checked)
                }
              >
                <span className='flex min-w-0 flex-col'>
                  {option.label && (
                    <span className='font-medium'>{option.label}</span>
                  )}
                  <span className='text-muted-foreground truncate text-xs'>
                    {option.url}
                  </span>
                </span>
              </DropdownMenuCheckboxItem>
            ))}
          </DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>
      <Button
        size='sm'
        variant='outline'
        onClick={() => {
          setBatchManageTargets([])
          setOpen('batch-manage')
        }}
      >
        <ListChecks className='h-4 w-4' aria-hidden='true' />
        {t('Manage in bulk')}
      </Button>
      <Button size='sm' onClick={() => setOpen('create')}>
        <Plus className='h-4 w-4' />
        {t('Create API Key')}
      </Button>
    </div>
  )
}
