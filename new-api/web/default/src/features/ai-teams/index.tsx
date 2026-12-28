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
import { useIsMutating, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Main } from '@/components/layout/components/main'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useAuthStore } from '@/stores/auth-store'

import { listTeams, listTeamTemplates } from './api'
import { ProjectDashboard } from './components/ProjectDashboard'
import { TeamEditor } from './components/TeamEditor'
import { dashboardTranslationNamespace } from './project-dashboard-i18n'

export function AITeams() {
  const { t } = useTranslation()
  const dashboard = useTranslation(dashboardTranslationNamespace)
  const [tab, setTab] = useState('configuration')
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [refreshRevision, setRefreshRevision] = useState(0)
  const saving = useIsMutating({ mutationKey: ['ai-teams'] }) > 0
  const queryKey = ['ai-teams', userId] as const
  const query = useQuery({
    queryKey,
    queryFn: listTeams,
    enabled: userId != null,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
  })
  const templates = useQuery({
    queryKey: ['ai-team-templates', userId],
    queryFn: listTeamTemplates,
    enabled: userId != null,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
  })
  return (
    <Main className='space-y-6'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <h1 className='text-2xl font-bold'>{t('AI Teams')}</h1>
        {tab === 'configuration' && (
          <Button
            type='button'
            variant='outline'
            disabled={query.isFetching || templates.isFetching || saving}
            onClick={async () => {
              const [result] = await Promise.all([
                query.refetch(),
                templates.refetch(),
              ])
              if (result.isSuccess) {
                setRefreshRevision((revision) => revision + 1)
              }
            }}
          >
            {t('Refresh configuration')}
          </Button>
        )}
      </div>
      <Tabs value={tab} onValueChange={(value) => setTab(String(value))}>
        <TabsList>
          <TabsTrigger value='configuration'>
            {dashboard.t('Team configuration')}
          </TabsTrigger>
          <TabsTrigger value='projects'>
            {dashboard.t('Project list')}
          </TabsTrigger>
        </TabsList>
        <TabsContent value='configuration' keepMounted className='space-y-6'>
          <p className='text-muted-foreground'>
            {t(
              'Edit team names and role models. Display names do not change the execution configuration. Team execution is not enabled yet.'
            )}
          </p>
          {query.isPending && <p role='status'>{t('Loading...')}</p>}
          {query.isError && (
            <p role='alert' className='text-destructive'>
              {t(
                'Unable to load team configuration. Please refresh to try again.'
              )}
            </p>
          )}
          {query.data?.length === 0 && <p>{t('No AI teams are available.')}</p>}
          {templates.isError && (
            <p role='alert' className='text-destructive'>
              {t('Unable to load team templates. Refresh to review upgrades.')}
            </p>
          )}
          {query.data?.map((team) => (
            <TeamEditor
              key={`${userId}-${team.id}-${refreshRevision}`}
              team={team}
              queryKey={queryKey}
              refreshing={query.isFetching}
              template={templates.data?.find(
                (template) => template.id === team.template_id
              )}
              templateRefreshing={templates.isFetching}
            />
          ))}
        </TabsContent>
        <TabsContent value='projects' keepMounted>
          <ProjectDashboard
            key={userId ?? 'signed-out'}
            active={tab === 'projects'}
            userId={userId}
          />
        </TabsContent>
      </Tabs>
    </Main>
  )
}
