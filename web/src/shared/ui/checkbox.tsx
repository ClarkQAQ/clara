import type { ComponentProps } from 'react'
import type { ExtraProps } from 'react-markdown'
import './checkbox.css'

export const checkboxClassName = 'form-checkbox'

type CheckboxProps = Omit<ComponentProps<'input'>, 'type' | 'role'> & {round?: boolean}

export function Checkbox({ className, round, ...props }: CheckboxProps) {
  return <input {...props} type="checkbox"
    className={[checkboxClassName, round && 'form-checkbox-round', className].filter(Boolean).join(' ')} />
}

export function MarkdownCheckbox({ node: _, type, ...props }: ComponentProps<'input'> & ExtraProps) {
  return type === 'checkbox' ? <Checkbox {...props} /> : <input {...props} type={type} />
}
