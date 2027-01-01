import 'package:duanju_app/local_store.dart';
import 'package:duanju_app/models.dart';
import 'package:duanju_app/vertical_feed_screen.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:media_kit/media_kit.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'fixtures.dart';
import 'player_fixtures.dart';

const _a = Drama(
  id: 'huangdou:1',
  source: 'huangdou',
  title: '甲剧',
  episodes: 3,
);

class _Repo extends FixtureRepository {
  final resolves = <String>[];

  @override
  Future<CatalogPage> recommendations(
    String genre, {
    bool more = false,
    bool force = false,
  }) async => CatalogPage(const [_a]);

  @override
  Future<DramaDetail> detail(Drama drama) async => DramaDetail(drama, [
    Episode({'id': '1', 'title': '第1集', 'currentEpisode': 1}, 1),
    Episode({'id': '2', 'title': '第2集', 'currentEpisode': 2}, 2),
  ]);

  @override
  Future<PlaybackPlan> resolve(
    Drama drama,
    Episode episode, {
    int quality = 0,
  }) async {
    resolves.add('${episode.number}');
    return PlaybackPlan(
      url: 'https://example.test/r${episode.number}.mp4',
      session: 'R${episode.number}-${resolves.length}',
    );
  }
}

Future<void> _pump(WidgetTester tester, int frames) async {
  for (var i = 0; i < frames; i++) {
    await tester.pump(const Duration(milliseconds: 20));
  }
}

void main() {
  late LocalStore store;

  setUp(() async {
    SharedPreferences.setMockInitialValues(const {});
    store = LocalStore(await SharedPreferences.getInstance());
  });

  tearDown(() => store.dispose());

  testWidgets(
    'background auto-pause stays paused on return: no loading hint, no false recovery',
    (tester) async {
      tester.view.devicePixelRatio = 1;
      tester.view.physicalSize = const Size(420, 880);
      addTearDown(tester.view.resetDevicePixelRatio);
      addTearDown(tester.view.resetPhysicalSize);
      final repo = _Repo();
      final platforms = <ScriptedPlayer>[];
      await tester.pumpWidget(
        MaterialApp(
          theme: ThemeData.dark(),
          home: Scaffold(
            body: VerticalFeedScreen(
              key: const ValueKey('feed'),
              repository: repo,
              store: store,
              embedded: true,
              active: true,
              singleDrama: _a,
              playerFactory: () {
                final p = ScriptedPlayer();
                platforms.add(p);
                return Player(platformPlayer: p);
              },
              videoBuilder: (controls) => controls,
            ),
          ),
        ),
      );
      await _pump(tester, 60);
      final player = platforms.last;
      final openedBefore = player.opened.length;
      final resolvesBefore = repo.resolves.length;
      expect(player.state.playing, isTrue);
      expect(find.textContaining('正在加载'), findsNothing);

      tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.paused);
      await _pump(tester, 20);
      expect(player.state.playing, isFalse, reason: '退到后台应自动暂停');

      tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
      await _pump(tester, 10);
      expect(player.state.playing, isFalse, reason: '回到前台应保持暂停，等用户点播放');
      expect(
        find.textContaining('正在加载'),
        findsNothing,
        reason: '暂停键与加载转圈不能同时出现',
      );

      await _pump(tester, 800);
      expect(
        player.opened.length,
        openedBefore,
        reason: '后台自动暂停不能被健康检查当成卡死而重新加载',
      );
      expect(repo.resolves.length, resolvesBefore);
      expect(find.textContaining('正在加载'), findsNothing);
      expect(find.textContaining('播放已中断'), findsNothing);

      await tester.tap(find.byKey(const ValueKey('feed-play-toggle')));
      await _pump(tester, 10);
      expect(player.state.playing, isTrue, reason: '用户点播放后应继续播放');
      expect(find.textContaining('正在加载'), findsNothing);
    },
  );
}
