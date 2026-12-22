import { useEffect, useState, useCallback } from 'react'
import { useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useQueryClient } from '@tanstack/react-query'
import { Loader2, Search, UserPlus, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import {
  createModelSpec,
  getEnabledChannelModels,
  searchUsersForWhitelist,
  updateModelSpec,
} from '../../api'
import { parseCapabilities } from '../../lib'
import { modelSpecsQueryKeys } from '../../lib/query-keys'
import {
  CAPABILITY_OPTIONS,
  modelSpecFormSchema,
  type AllowedUserSummary,
  type ModelSpecFormValues,
  type ModelSpec,
} from '../../types'

interface ModelSpecMutateDrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: ModelSpec | null
}

export function ModelSpecMutateDrawer({
  open,
  onOpenChange,
  currentRow,
}: ModelSpecMutateDrawerProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const isEditing = Boolean(currentRow?.id)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [selectedUsers, setSelectedUsers] = useState<AllowedUserSummary[]>([])
  const [userKeyword, setUserKeyword] = useState('')
  const [userPage, setUserPage] = useState(1)
  const [searchVersion, setSearchVersion] = useState(0)
  const [searchFailed, setSearchFailed] = useState(false)
  const [moreUsers, setMoreUsers] = useState(false)
  const [searchingUsers, setSearchingUsers] = useState(false)
  const [searchResults, setSearchResults] = useState<AllowedUserSummary[]>([])
  const [enabledModels, setEnabledModels] = useState<string[]>([])

  const form = useForm<ModelSpecFormValues>({
    resolver: zodResolver(modelSpecFormSchema),
    defaultValues: {
      model_name: '',
      context_length: 0,
      max_output_tokens: 0,
      capabilities: [],
      description: '',
      icon: '',
      release_date: '',
      knowledge_cutoff: '',
      parameter_count: '',
      visibility: 'public',
      allowed_user_ids: [],
      status: true,
    },
  })

  const visibility = form.watch('visibility')

  useEffect(() => {
    if (!open || isEditing) return
    let cancelled = false
    getEnabledChannelModels()
      .then((models) => {
        if (!cancelled) setEnabledModels(models)
      })
      .catch(() => {})
    return () => {
      cancelled = true
    }
  }, [open, isEditing])

  // Reset form when drawer opens/closes or currentRow changes
  useEffect(() => {
    if (open && currentRow) {
      const initialUsers = currentRow.allowed_users ?? []
      const initialIds = initialUsers.map((u) => u.id)
      setSelectedUsers(initialUsers)
      setUserKeyword('')
      setUserPage(1)
      setSearchResults([])
      form.reset({
        model_name: currentRow.model_name,
        context_length: currentRow.context_length,
        max_output_tokens: currentRow.max_output_tokens,
        capabilities: parseCapabilities(currentRow.capabilities),
        description: currentRow.description || '',
        icon: currentRow.icon || '',
        release_date: currentRow.release_date || '',
        knowledge_cutoff: currentRow.knowledge_cutoff || '',
        parameter_count: currentRow.parameter_count || '',
        visibility: currentRow.visibility === 'private' ? 'private' : 'public',
        allowed_user_ids: initialIds,
        status: currentRow.status === 1,
      })
    } else if (open && !currentRow) {
      setSelectedUsers([])
      setUserKeyword('')
      setUserPage(1)
      setSearchResults([])
      form.reset({
        model_name: '',
        context_length: 0,
        max_output_tokens: 0,
        capabilities: [],
        description: '',
        icon: '',
        release_date: '',
        knowledge_cutoff: '',
        parameter_count: '',
        visibility: 'public',
        allowed_user_ids: [],
        status: true,
      })
    }
  }, [open, currentRow, form])

  useEffect(() => {
    const query = userKeyword.trim()
    setSearchResults([])
    setSearchFailed(false)
    setMoreUsers(false)
    if (!query || !open || visibility !== 'private') {
      setSearchingUsers(false)
      return
    }
    let cancelled = false
    setSearchingUsers(true)
    const timer = setTimeout(async () => {
      try {
        const result = await searchUsersForWhitelist(query, userPage)
        if (cancelled) return
        setSearchResults(result.items)
        setMoreUsers(result.total > userPage * 20)
      } catch {
        if (!cancelled) setSearchFailed(true)
      } finally {
        if (!cancelled) setSearchingUsers(false)
      }
    }, 300)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [open, visibility, userKeyword, userPage, searchVersion])

  const handleSearchUsers = () => {
    setSearchVersion((v) => v + 1)
  }

  const handleAddAllowedUser = useCallback(
    (user: AllowedUserSummary) => {
      if (selectedUsers.some((u) => u.id === user.id)) return
      const next = [...selectedUsers, user]
      setSelectedUsers(next)
      form.setValue(
        'allowed_user_ids',
        next.map((u) => u.id),
        { shouldDirty: true }
      )
    },
    [selectedUsers, form]
  )

  const handleRemoveAllowedUser = useCallback(
    (userId: number) => {
      const next = selectedUsers.filter((u) => u.id !== userId)
      setSelectedUsers(next)
      form.setValue(
        'allowed_user_ids',
        next.map((u) => u.id),
        { shouldDirty: true }
      )
    },
    [selectedUsers, form]
  )

  const onSubmit = useCallback(
    async (values: ModelSpecFormValues) => {
      setIsSubmitting(true)
      try {
        const submitData = {
          model_name: values.model_name,
          context_length: values.context_length,
          max_output_tokens: values.max_output_tokens,
          capabilities: values.capabilities,
          description: values.description,
          icon: values.icon,
          release_date: values.release_date,
          knowledge_cutoff: values.knowledge_cutoff,
          parameter_count: values.parameter_count,
          visibility: values.visibility,
          allowed_user_ids: values.allowed_user_ids,
          status: values.status ? 1 : 0,
        }

        const response = isEditing
          ? await updateModelSpec({ ...submitData, id: currentRow!.id })
          : await createModelSpec(submitData)

        if (response.success) {
          toast.success(
            isEditing
              ? t('Model spec updated successfully')
              : t('Model spec created successfully')
          )
          queryClient.invalidateQueries({
            queryKey: modelSpecsQueryKeys.lists(),
          })
          onOpenChange(false)
        } else {
          toast.error(response.message || t('Operation failed'))
        }
      } catch (error: unknown) {
        toast.error((error as Error)?.message || t('Operation failed'))
      } finally {
        setIsSubmitting(false)
      }
    },
    [isEditing, currentRow, queryClient, onOpenChange, t]
  )

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent className='flex h-dvh w-full flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl'>
        <SheetHeader className='border-b px-4 py-3 text-start sm:px-6 sm:py-4'>
          <SheetTitle>
            {isEditing ? t('Edit Model Spec') : t('Create Model Spec')}
          </SheetTitle>
          <SheetDescription>
            {isEditing
              ? t("Update model spec and click save when you're done.")
              : t('Add a new model spec to enrich model catalog display.')}
          </SheetDescription>
        </SheetHeader>

        <Form {...form}>
          <form
            id='model-spec-form'
            onSubmit={form.handleSubmit(onSubmit)}
            className='flex-1 space-y-4 overflow-y-auto px-3 py-3 pb-4 sm:space-y-6 sm:px-4'
          >
            {/* Basic Information */}
            <div className='space-y-4'>
              <h3 className='text-sm font-semibold'>
                {t('Basic Information')}
              </h3>

              <FormField
                control={form.control}
                name='model_name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Model Name *')}</FormLabel>
                    <FormControl>
                      <Input
                        list='model-spec-enabled-models'
                        placeholder={t('gpt-4, claude-3-opus, etc.')}
                        {...field}
                        disabled={isEditing}
                      />
                    </FormControl>
                    <datalist id='model-spec-enabled-models'>
                      {enabledModels.map((name) => (
                        <option key={name} value={name} />
                      ))}
                    </datalist>
                    <FormDescription>
                      {t('The model name must match an existing pricing model')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='description'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Description')}</FormLabel>
                    <FormControl>
                      <Textarea
                        placeholder={t('Describe this model...')}
                        rows={3}
                        {...field}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={form.control}
                name='icon'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Icon')}</FormLabel>
                    <FormControl>
                      <Input
                        placeholder={t('OpenAI, Anthropic, etc.')}
                        {...field}
                      />
                    </FormControl>
                    <FormDescription className='text-xs'>
                      {t('@lobehub/icons key')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>

            {/* Specifications */}
            <div className='space-y-4'>
              <h3 className='text-sm font-semibold'>{t('Specifications')}</h3>

              <div className='grid grid-cols-2 gap-4'>
                <FormField
                  control={form.control}
                  name='context_length'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Context Length')}</FormLabel>
                      <FormControl>
                        <Input
                          type='number'
                          placeholder='0'
                          {...field}
                          onChange={(e) =>
                            field.onChange(parseInt(e.target.value) || 0)
                          }
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <FormField
                  control={form.control}
                  name='max_output_tokens'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Max Output Tokens')}</FormLabel>
                      <FormControl>
                        <Input
                          type='number'
                          placeholder='0'
                          {...field}
                          onChange={(e) =>
                            field.onChange(parseInt(e.target.value) || 0)
                          }
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </div>

              <FormField
                control={form.control}
                name='capabilities'
                render={() => (
                  <FormItem>
                    <FormLabel>{t('Capabilities')}</FormLabel>
                    <div className='grid grid-cols-3 gap-3'>
                      {CAPABILITY_OPTIONS.map((option) => (
                        <FormField
                          key={option.value}
                          control={form.control}
                          name='capabilities'
                          render={({ field }) => {
                            return (
                              <FormItem
                                key={option.value}
                                className='flex flex-row items-start space-y-0 space-x-2'
                              >
                                <FormControl>
                                  <Checkbox
                                    checked={field.value?.includes(
                                      option.value
                                    )}
                                    onCheckedChange={(checked) => {
                                      const current = field.value || []
                                      if (checked) {
                                        field.onChange([
                                          ...current,
                                          option.value,
                                        ])
                                      } else {
                                        field.onChange(
                                          current.filter(
                                            (v) => v !== option.value
                                          )
                                        )
                                      }
                                    }}
                                  />
                                </FormControl>
                                <Label className='cursor-pointer font-normal'>
                                  {option.label}
                                </Label>
                              </FormItem>
                            )
                          }}
                        />
                      ))}
                    </div>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>

            {/* Metadata */}
            <div className='space-y-4'>
              <h3 className='text-sm font-semibold'>{t('Metadata')}</h3>

              <div className='grid grid-cols-2 gap-4'>
                <FormField
                  control={form.control}
                  name='release_date'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Release Date')}</FormLabel>
                      <FormControl>
                        <Input placeholder='2024-01' {...field} />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                <FormField
                  control={form.control}
                  name='knowledge_cutoff'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Knowledge Cutoff')}</FormLabel>
                      <FormControl>
                        <Input placeholder='2024-06' {...field} />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </div>

              <FormField
                control={form.control}
                name='parameter_count'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Parameter Count')}</FormLabel>
                    <FormControl>
                      <Input placeholder='1.76T' {...field} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>

            {/* Access Control / Whitelist */}
            <div className='space-y-4'>
              <h3 className='text-sm font-semibold'>访问权限与白名单</h3>

              <FormField
                control={form.control}
                name='visibility'
                render={({ field }) => (
                  <FormItem className='flex items-center justify-between rounded-lg border p-4'>
                    <div className='space-y-0.5 pr-4'>
                      <FormLabel className='text-base'>
                        隐藏模型（仅白名单账号可用）
                      </FormLabel>
                      <FormDescription>
                        开启后官网首页与模型广场不展示该模型，仅下方白名单账号与管理员可调用
                      </FormDescription>
                    </div>
                    <FormControl>
                      <Switch
                        checked={field.value === 'private'}
                        onCheckedChange={(checked) =>
                          field.onChange(checked ? 'private' : 'public')
                        }
                      />
                    </FormControl>
                  </FormItem>
                )}
              />

              {visibility === 'private' && (
                <div className='bg-muted/30 space-y-3 rounded-lg border p-4'>
                  <div className='flex items-center justify-between'>
                    <Label className='text-sm font-medium'>
                      已授权账号（{selectedUsers.length}）
                    </Label>
                    <span className='text-muted-foreground text-xs'>
                      管理员账号默认可访问
                    </span>
                  </div>

                  {selectedUsers.length > 0 ? (
                    <div className='flex flex-wrap gap-2'>
                      {selectedUsers.map((u) => (
                        <span
                          key={u.id}
                          className='bg-background inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs'
                        >
                          <span className='font-medium'>{u.username}</span>
                          {u.display_name && u.display_name !== u.username && (
                            <span className='text-muted-foreground'>
                              ({u.display_name})
                            </span>
                          )}
                          <span className='text-muted-foreground font-mono'>
                            #{u.id}
                          </span>
                          <button
                            type='button'
                            aria-label={`移除 ${u.username}`}
                            onClick={() => handleRemoveAllowedUser(u.id)}
                            className='text-muted-foreground hover:text-destructive ml-0.5 rounded'
                          >
                            <X className='h-3.5 w-3.5' />
                          </button>
                        </span>
                      ))}
                    </div>
                  ) : (
                    <p className='text-muted-foreground text-xs'>
                      暂未添加普通账号，目前仅管理员可调用此模型。
                    </p>
                  )}

                  <div className='flex gap-2'>
                    <Input
                      placeholder='输入用户名、昵称、邮箱或账号 ID 搜索...'
                      value={userKeyword}
                      onChange={(e) => {
                        setUserPage(1)
                        setUserKeyword(e.target.value)
                      }}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                          e.preventDefault()
                          handleSearchUsers()
                        }
                      }}
                    />
                    <Button
                      type='button'
                      variant='outline'
                      disabled={searchingUsers || !userKeyword.trim()}
                      onClick={() => handleSearchUsers()}
                    >
                      {searchingUsers ? (
                        <Loader2 className='mr-1.5 h-4 w-4 animate-spin' />
                      ) : (
                        <Search className='mr-1.5 h-4 w-4' />
                      )}
                      {searchFailed ? t('Retry') : t('Search')}
                    </Button>
                  </div>

                  {searchFailed && (
                    <p role='alert'>{t('Failed to load users')}</p>
                  )}
                  {userKeyword.trim() &&
                    !searchingUsers &&
                    !searchFailed &&
                    searchResults.length === 0 && (
                      <p role='status'>{t('No Users Found')}</p>
                    )}
                  {searchResults.length > 0 && (
                    <div className='bg-background max-h-48 divide-y overflow-y-auto rounded-md border'>
                      {searchResults.map((u) => {
                        const added = selectedUsers.some((s) => s.id === u.id)
                        return (
                          <div
                            key={u.id}
                            className='flex items-center justify-between px-3 py-2 text-xs'
                          >
                            <div className='min-w-0 truncate'>
                              <span className='font-medium'>{u.username}</span>
                              {u.display_name &&
                                u.display_name !== u.username && (
                                  <span className='text-muted-foreground ml-1.5'>
                                    {u.display_name}
                                  </span>
                                )}
                              {u.email && (
                                <span className='text-muted-foreground ml-1.5'>
                                  {u.email}
                                </span>
                              )}
                              <span className='text-muted-foreground ml-1.5 font-mono'>
                                #{u.id}
                              </span>
                            </div>
                            <Button
                              type='button'
                              size='sm'
                              variant={added ? 'ghost' : 'secondary'}
                              disabled={added}
                              onClick={() => handleAddAllowedUser(u)}
                              className='ml-2 h-7 shrink-0 px-2 text-xs'
                            >
                              {added ? (
                                '已添加'
                              ) : (
                                <>
                                  <UserPlus className='mr-1 h-3.5 w-3.5' />
                                  添加
                                </>
                              )}
                            </Button>
                          </div>
                        )
                      })}
                    </div>
                  )}
                  {!searchingUsers &&
                    !searchFailed &&
                    (userPage > 1 || moreUsers) && (
                      <div className='flex items-center justify-center gap-2'>
                        <Button
                          type='button'
                          variant='outline'
                          disabled={userPage === 1}
                          onClick={() => setUserPage((v) => v - 1)}
                        >
                          {t('Previous page')}
                        </Button>
                        {userPage}
                        <Button
                          type='button'
                          variant='outline'
                          disabled={!moreUsers}
                          onClick={() => setUserPage((v) => v + 1)}
                        >
                          {t('Next page')}
                        </Button>
                      </div>
                    )}
                </div>
              )}
            </div>

            {/* Status */}
            <FormField
              control={form.control}
              name='status'
              render={({ field }) => (
                <FormItem className='flex items-center justify-between rounded-lg border p-4'>
                  <div className='space-y-0.5'>
                    <FormLabel className='text-base'>{t('Enabled')}</FormLabel>
                    <FormDescription>
                      {t('Enable or disable this model spec')}
                    </FormDescription>
                  </div>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </FormItem>
              )}
            />
          </form>
        </Form>

        <SheetFooter className='grid grid-cols-2 gap-2 border-t px-4 py-3 sm:flex sm:px-6 sm:py-4'>
          <SheetClose
            render={<Button variant='outline' disabled={isSubmitting} />}
          >
            {t('Cancel')}
          </SheetClose>
          <Button form='model-spec-form' type='submit' disabled={isSubmitting}>
            {isSubmitting && <Loader2 className='mr-2 h-4 w-4 animate-spin' />}
            {isEditing ? t('Update') : t('Create')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
