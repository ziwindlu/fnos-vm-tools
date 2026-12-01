#!/usr/bin/env ruby
# frozen_string_literal: true

# check-release-workflow.sh 的降级实现：真正解析 YAML，再逐条断言发布 workflow
# 的关键字段（触发条件、权限、matrix、产物上传/下载、Release 幂等、无 secret、
# 无 sudo）。断言失败即非零退出。
require 'yaml'

path = ARGV[0] or abort('用法: check-release-workflow.rb <workflow.yml>')
text = File.read(path, encoding: 'UTF-8')

begin
  doc = YAML.safe_load(text, permitted_classes: [], aliases: true)
rescue Psych::SyntaxError => e
  abort "  FAIL YAML 解析失败: #{e.message}"
end
abort '  FAIL YAML 根节点不是映射' unless doc.is_a?(Hash)

$checks = 0

def ok(msg)
  $checks += 1
  puts "  ok   #{msg}"
end

def expect(cond, msg, detail = nil)
  return if cond

  warn "  FAIL #{msg}"
  warn "       #{detail}" if detail
  exit 1
end

def steps_of(job)
  Array(job.is_a?(Hash) ? job['steps'] : nil)
end

def uses_of(steps)
  steps.map { |s| s['uses'].to_s }
end

def runs_of(steps)
  steps.map { |s| s['run'].to_s }
end

# YAML 1.1 把裸 `on` 解析成 true，GitHub Actions 用 YAML 1.2；两种都接受。
trigger = doc['on'] || doc[true]
expect(trigger.is_a?(Hash), 'workflow 缺少 on 触发定义')
expect(!trigger.key?('push') || trigger['push'].is_a?(Hash), 'on.push 必须是映射')

push = trigger['push']
expect(push.is_a?(Hash), '缺少 on.push（tag 触发）')
expect(Array(push['tags']).map(&:to_s).include?('v*'), 'on.push.tags 必须包含 v*', "实际: #{push['tags'].inspect}")
expect(!push.key?('branches'), 'on.push 只应用 tag 触发，不应同时配 branches', "实际: #{push['branches'].inspect}")
ok '触发条件: push tag v*'

dispatch = trigger['workflow_dispatch']
expect(dispatch.is_a?(Hash), '缺少 on.workflow_dispatch（手动重跑）')
expect(dispatch.dig('inputs', 'version').is_a?(Hash), 'workflow_dispatch 需要 version 输入（手动重跑时没有 tag）')
ok '触发条件: workflow_dispatch + version 输入'

jobs = doc['jobs']
expect(jobs.is_a?(Hash), '缺少 jobs')
build = jobs['build']
publish = jobs['publish']
expect(build.is_a?(Hash), '缺少 job build')
expect(publish.is_a?(Hash), '缺少 job publish')

# 写权限必须只下沉到 publish job：workflow 级与 build job 都只能是只读
# （LZFW-219 第 7 条）。这里不接受「workflow 级 contents: write」。
top_permissions = doc['permissions']
top_contents = top_permissions.is_a?(Hash) ? top_permissions['contents'].to_s : ''
expect(top_contents == 'read',
       'workflow 级 permissions.contents 必须显式为 read（写权限只给 publish job）', "实际: #{top_permissions.inspect}")
build_permissions = build['permissions']
build_write = build_permissions.is_a?(Hash) && build_permissions['contents'].to_s == 'write'
expect(!build_write, 'build job 不应声明 contents: write（它只读仓库）', "实际: #{build_permissions.inspect}")
publish_permissions = publish['permissions']
expect(publish_permissions.is_a?(Hash) && publish_permissions['contents'].to_s == 'write',
       'publish job 必须单独声明 permissions.contents: write', "实际: #{publish_permissions.inspect}")
ok '权限: workflow/build 只读，contents: write 仅 publish job'

expect(build['runs-on'].to_s == 'ubuntu-latest', 'job build 必须 runs-on: ubuntu-latest', "实际: #{build['runs-on'].inspect}")
matrix = build.dig('strategy', 'matrix') || {}
archs = Array(matrix['arch'] || matrix['goarch'])
if archs.empty?
  archs = Array(matrix['include']).flat_map { |item| Array(item['arch'] || item['goarch']) }
end
expect(archs.map(&:to_s).sort == %w[amd64 arm64],
       'job build 的 matrix 必须覆盖 amd64 与 arm64', "实际: #{archs.inspect}")
ok 'job build: ubuntu-latest + matrix amd64/arm64'

build_steps = steps_of(build)
build_uses = uses_of(build_steps)
build_runs = runs_of(build_steps).join("\n")

expect(build_uses.any? { |u| u.start_with?('actions/checkout@') }, 'job build 缺少 actions/checkout')
setup_go = build_steps.find { |s| s['uses'].to_s.start_with?('actions/setup-go@') }
expect(!setup_go.nil?, 'job build 缺少 actions/setup-go')
go_with = setup_go['with'] || {}
expect(go_with['go-version-file'].to_s == 'go.mod',
       'actions/setup-go 必须用 go-version-file: go.mod（版本跟 go.mod 走）', "实际: #{go_with.inspect}")
ok 'job build: checkout + setup-go(go-version-file: go.mod)'

expect(build_runs.include?('scripts/verify.sh'), 'job build 必须先跑 bash scripts/verify.sh')
expect(build_runs.include?('scripts/release.sh'), 'job build 必须调用 bash scripts/release.sh')
ok 'job build: 先 verify.sh，再 release.sh'

upload = build_steps.find { |s| s['uses'].to_s.start_with?('actions/upload-artifact@') }
expect(!upload.nil?, 'job build 缺少 actions/upload-artifact')
expect((upload['with'] || {})['path'].to_s.include?('dist'), 'upload-artifact 的 path 必须包含 dist', "实际: #{(upload['with'] || {}).inspect}")
ok 'job build: 上传 dist/ 产物'

expect(Array(publish['needs']).map(&:to_s).include?('build'), 'job publish 必须 needs: build', "实际: #{publish['needs'].inspect}")
publish_steps = steps_of(publish)
publish_uses = uses_of(publish_steps)
publish_runs = runs_of(publish_steps).join("\n")

expect(publish_uses.any? { |u| u.start_with?('actions/download-artifact@') }, 'job publish 缺少 actions/download-artifact')
expect(publish_runs.include?('gh release create'), 'job publish 必须用 gh release create 建 Release')
expect(publish_runs.include?('--clobber') && (publish_runs.include?('gh release upload') || publish_runs.include?('gh release edit')),
       'Release 必须幂等：已存在时 gh release upload --clobber / edit 而不是失败')
ok 'job publish: 下载产物 + gh release create/幂等更新'

# tag 防护（LZFW-219 第 1 条）：手动 dispatch 填一个不存在的版本号时，
# 必须先失败退出，且绝不创建指向默认分支 HEAD 的 tag。
publish_checkout = publish_steps.find { |s| s['uses'].to_s.start_with?('actions/checkout@') }
expect(!publish_checkout.nil?, 'job publish 缺少 actions/checkout')
publish_checkout_with = publish_checkout['with'] || {}
expect(publish_checkout_with['fetch-depth'].to_s == '0',
       'publish job 的 checkout 必须 fetch-depth: 0（否则 workflow_dispatch 看不到已有 tag）',
       "实际: #{publish_checkout_with.inspect}")
expect(publish_runs.include?('check-release-tag.sh'),
       'publish 必须先用 scripts/check-release-tag.sh 校验版本号对应的 tag 已存在')
expect(publish_runs.include?('--verify-tag'),
       'gh release create 必须带 --verify-tag：tag 不存在时失败而不是新建 tag')
ok 'tag 防护: fetch-depth 0 + check-release-tag.sh + --verify-tag'

token = publish_steps.any? do |step|
  (step['env'] || {}).to_h.any? do |key, value|
    key.to_s == 'GH_TOKEN' && ['${{ secrets.GITHUB_TOKEN }}', '${{ github.token }}'].include?(value.to_s.strip)
  end
end
expect(token, 'job publish 的 GH_TOKEN 必须来自内置 GITHUB_TOKEN / github.token（不引入自定义 secret）')
ok 'job publish: 使用内置 GITHUB_TOKEN，无自定义 secret'

secret_names = text.scan(/secrets\.([[:alnum:]_]+)/).flatten.uniq
bad_secrets = secret_names - ['GITHUB_TOKEN']
expect(bad_secrets.empty?, '不得引用 GITHUB_TOKEN 之外的仓库 secret', "实际: #{bad_secrets.inspect}")
ok '无自定义 secret 引用'

expect(!text.lines.any? { |line| line.include?('sudo ') }, 'workflow 不得依赖 sudo')
ok 'workflow 不依赖 sudo'

puts "PASS: #{$checks} 项 workflow 关键字段断言通过"
